/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 * SPDX-License-Identifier: Apache-2.0
 *
 * Helpers for the result contract: build a ResultSpec (JSON Schema) from a
 * protobuf-es message descriptor and decode a TurnResult back into the message.
 */

import {
  fromJson,
  ScalarType,
  type DescField,
  type DescMessage,
  type JsonValue,
  type MessageShape,
} from "@bufbuild/protobuf";
import type { TurnResult } from "./gen/llmv1/llm_pb.js";
import { TurnResultFailure } from "./gen/llmv1/llm_pb.js";
import type { ConversationEvent, ConversationEventType } from "./events.js";

type JsonSchema = Record<string, unknown>;

/** A ResultSpec as accepted by `LLMOptions.resultSpec`. */
export type ResultSpecInit = {
  jsonSchema: string;
  name: string;
  maxCorrections?: number;
};

function scalarSchema(t: ScalarType): JsonSchema {
  switch (t) {
    case ScalarType.STRING:
      return { type: "string" };
    case ScalarType.BOOL:
      return { type: "boolean" };
    case ScalarType.BYTES:
      return { type: "string", contentEncoding: "base64" };
    case ScalarType.FLOAT:
    case ScalarType.DOUBLE:
      return { type: "number" };
    case ScalarType.INT32:
    case ScalarType.SINT32:
    case ScalarType.SFIXED32:
      return { type: "integer" };
    case ScalarType.UINT32:
    case ScalarType.FIXED32:
      return { type: "integer", minimum: 0 };
    default:
      // 64-bit integers are JSON strings in proto3 JSON; accept either form.
      return { type: ["integer", "string"] };
  }
}

function fieldSchema(f: DescField, seen: Set<string>): JsonSchema {
  switch (f.fieldKind) {
    case "scalar":
      return scalarSchema(f.scalar);
    case "enum":
      return { enum: f.enum.values.map((v) => v.name) };
    case "message":
      return messageSchema(f.message, seen);
    case "list":
      return {
        type: "array",
        items:
          f.listKind === "scalar"
            ? scalarSchema(f.scalar)
            : f.listKind === "enum"
              ? { enum: f.enum.values.map((v) => v.name) }
              : messageSchema(f.message, seen),
      };
    case "map":
      return {
        type: "object",
        additionalProperties:
          f.mapKind === "scalar"
            ? scalarSchema(f.scalar)
            : f.mapKind === "enum"
              ? { enum: f.enum.values.map((v) => v.name) }
              : messageSchema(f.message, seen),
      };
    default:
      return {};
  }
}

function messageSchema(desc: DescMessage, seen: Set<string>): JsonSchema {
  switch (desc.typeName) {
    case "google.protobuf.Timestamp":
    case "google.protobuf.Duration":
    case "google.protobuf.FieldMask":
      return { type: "string" };
    case "google.protobuf.Struct":
    case "google.protobuf.Any":
      return { type: "object" };
    case "google.protobuf.Value":
      return {};
    case "google.protobuf.ListValue":
      return { type: "array" };
  }
  if (seen.has(desc.typeName)) {
    // Recursive types cannot be expanded; accept any object.
    return { type: "object" };
  }
  const next = new Set(seen).add(desc.typeName);
  const properties: Record<string, JsonSchema> = {};
  for (const f of desc.fields) {
    properties[f.jsonName] = fieldSchema(f, next);
  }
  return { type: "object", properties, additionalProperties: false };
}

/** JSON Schema (proto3 JSON mapping) for a message descriptor. */
export function jsonSchemaFromMessage(schema: DescMessage): JsonSchema {
  return messageSchema(schema, new Set());
}

/** Build a ResultSpec for `LLMOptions.resultSpec` from a message descriptor. */
export function resultSpecFromMessage(
  schema: DescMessage,
  opts?: { name?: string; maxCorrections?: number }
): ResultSpecInit {
  return {
    jsonSchema: JSON.stringify(jsonSchemaFromMessage(schema)),
    name: opts?.name ?? schema.name,
    ...(opts?.maxCorrections !== undefined
      ? { maxCorrections: opts.maxCorrections }
      : {}),
  };
}

export type TurnResultErrorKind = "NOT_SUBMITTED" | "INVALID" | "CANCELED";

/** Thrown by decodeTurnResult when the turn did not end with a valid result. */
export class TurnResultError extends Error {
  readonly kind: TurnResultErrorKind;
  readonly lastErrors: string[];
  constructor(kind: TurnResultErrorKind, message: string, lastErrors: string[] = []) {
    super(message);
    this.name = "TurnResultError";
    this.kind = kind;
    this.lastErrors = lastErrors;
  }
}

export class TurnResultNotSubmittedError extends TurnResultError {
  constructor(lastErrors: string[] = []) {
    super("NOT_SUBMITTED", "turn ended without submitting a result", lastErrors);
    this.name = "TurnResultNotSubmittedError";
  }
}

export class TurnResultInvalidError extends TurnResultError {
  constructor(lastErrors: string[] = []) {
    super(
      "INVALID",
      `result failed validation${lastErrors.length ? `: ${lastErrors.join("; ")}` : ""}`,
      lastErrors
    );
    this.name = "TurnResultInvalidError";
  }
}

export class TurnResultCanceledError extends TurnResultError {
  constructor(lastErrors: string[] = []) {
    super("CANCELED", "turn was canceled before a result was submitted", lastErrors);
    this.name = "TurnResultCanceledError";
  }
}

type TurnResultEvent = Extract<
  ConversationEvent,
  { type: ConversationEventType.TurnResult }
>;

/** True when the result JSON was recovered from the final assistant text, not submit_result. */
export function turnResultRecoveredFromText(
  frame: TurnResult | TurnResultEvent
): boolean {
  if ("outcome" in frame) return frame.recoveredFromText === true;
  return (frame as { recoveredFromText?: boolean }).recoveredFromText === true;
}

/**
 * Decode a TurnResult (the proto frame message or the mapped conversation
 * event) into the message type. Throws a typed TurnResultError on failure.
 */
export function decodeTurnResult<Desc extends DescMessage>(
  frame: TurnResult | TurnResultEvent,
  messageSchema: Desc
): MessageShape<Desc> {
  let json: string | undefined;
  let failure: TurnResultErrorKind | "unspecified" | undefined;
  let lastErrors: string[] = [];
  if ("outcome" in frame) {
    lastErrors = frame.lastErrors?.errors ? [...frame.lastErrors.errors] : [];
    if (frame.outcome.case === "json") json = frame.outcome.value;
    else if (frame.outcome.case === "failure") {
      const v = frame.outcome.value;
      failure =
        v === TurnResultFailure.NOT_SUBMITTED
          ? "NOT_SUBMITTED"
          : v === TurnResultFailure.INVALID
            ? "INVALID"
            : v === TurnResultFailure.CANCELED
              ? "CANCELED"
              : "unspecified";
    }
  } else {
    lastErrors = frame.lastErrors ? [...frame.lastErrors] : [];
    json = frame.json;
    if (json === undefined && frame.failure) {
      failure =
        frame.failure === "not_submitted"
          ? "NOT_SUBMITTED"
          : frame.failure === "invalid"
            ? "INVALID"
            : frame.failure === "canceled"
              ? "CANCELED"
              : "unspecified";
    }
  }
  if (json === undefined) {
    switch (failure) {
      case "INVALID":
        throw new TurnResultInvalidError(lastErrors);
      case "CANCELED":
        throw new TurnResultCanceledError(lastErrors);
      default:
        throw new TurnResultNotSubmittedError(lastErrors);
    }
  }
  let parsed: JsonValue;
  try {
    parsed = JSON.parse(json) as JsonValue;
  } catch (e) {
    throw new TurnResultInvalidError([`result is not valid JSON: ${String(e)}`]);
  }
  try {
    return fromJson(messageSchema, parsed) as MessageShape<Desc>;
  } catch (e) {
    throw new TurnResultInvalidError([`result does not match message: ${String(e)}`]);
  }
}
