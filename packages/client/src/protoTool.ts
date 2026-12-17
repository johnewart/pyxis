/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 * SPDX-License-Identifier: Apache-2.0
 */

/**
 * Tools whose arguments are declared as a proto message.
 *
 * Define the arguments in your own .proto (importing "llmv1/tool_args.proto"
 * for descriptions, required fields and enum values), generate it with
 * protoc-gen-es, and register the tool with {@link protoTool}: llmd receives
 * the message's descriptor and generates the JSON Schema the model sees, and
 * your `execute` receives the decoded, typed message. You never write a JSON
 * Schema. (Tools that only have a JSON Schema should be served as MCP tools.)
 */
import {
  create,
  fromJson,
  getOption,
  toBinary,
  type DescEnum,
  type DescFile,
  type DescMessage,
  type JsonValue,
  type MessageShape,
} from "@bufbuild/protobuf";
import { FileDescriptorSetSchema } from "@bufbuild/protobuf/wkt";
import {
  ToolArgumentsMessageSchema,
  type ToolArgumentsMessage,
} from "./gen/llmv1/llm_pb.js";
import { value as enumValueOption } from "./gen/llmv1/tool_args_pb.js";
import type { ClientTool, ClientToolResult } from "./llm.js";

/**
 * The ToolArgumentsMessage for a generated message: its full name and a
 * FileDescriptorSet with its file and every file that imports, dependencies
 * first. llmd resolves it and generates the tool's schema.
 */
export function argumentsMessageFor(desc: DescMessage): ToolArgumentsMessage {
  const files: DescFile[] = [];
  const seen = new Set<string>();
  const visit = (f: DescFile) => {
    if (seen.has(f.proto.name)) return;
    seen.add(f.proto.name);
    for (const dep of f.dependencies) visit(dep);
    files.push(f);
  };
  visit(desc.file);
  const set = create(FileDescriptorSetSchema, { file: files.map((f) => f.proto) });
  return create(ToolArgumentsMessageSchema, {
    messageName: desc.typeName,
    fileDescriptorSet: toBinary(FileDescriptorSetSchema, set),
  });
}

/**
 * Decodes tool arguments (as the model sent them, already checked by llmd
 * against the generated schema) into the message: enum values the model was
 * shown via (llm.v1.value) are mapped to enum names, then fromJson decodes,
 * rejecting unknown fields. Mirrors llmd's toolschema.Unmarshal.
 */
export function decodeToolArgs<Desc extends DescMessage>(
  desc: Desc,
  args: unknown
): MessageShape<Desc> {
  const json = mapEnumValues(structuredClone(args ?? {}), desc);
  return fromJson(desc, json as JsonValue);
}

function mapEnumValues(v: unknown, desc: DescMessage): unknown {
  if (
    v === null ||
    typeof v !== "object" ||
    Array.isArray(v) ||
    desc.typeName.startsWith("google.protobuf.")
  ) {
    return v;
  }
  const obj = v as Record<string, unknown>;
  for (const [k, val] of Object.entries(obj)) {
    const f = desc.fields.find((f) => f.name === k || f.jsonName === k);
    if (!f) continue; // fromJson reports the unknown field
    switch (f.fieldKind) {
      case "enum":
        obj[k] = mapEnumValue(f.enum, val);
        break;
      case "message":
        obj[k] = mapEnumValues(val, f.message);
        break;
      case "list":
        if (Array.isArray(val)) {
          obj[k] = val.map((e) =>
            f.listKind === "enum"
              ? mapEnumValue(f.enum, e)
              : f.listKind === "message"
                ? mapEnumValues(e, f.message)
                : e
          );
        }
        break;
      case "map":
        if (val !== null && typeof val === "object" && !Array.isArray(val)) {
          const m = val as Record<string, unknown>;
          for (const mk of Object.keys(m)) {
            if (f.mapKind === "enum") m[mk] = mapEnumValue(f.enum, m[mk]);
            else if (f.mapKind === "message") m[mk] = mapEnumValues(m[mk], f.message);
          }
        }
        break;
    }
  }
  return obj;
}

function mapEnumValue(e: DescEnum, val: unknown): unknown {
  if (typeof val !== "string" || val === "") return val;
  const hit = e.values.find((ev) => getOption(ev, enumValueOption) === val);
  return hit ? hit.name : val;
}

/** A {@link ClientTool} whose arguments are the proto message `arguments`. */
export type ProtoToolSpec<Desc extends DescMessage> = Omit<
  ClientTool,
  "parameters" | "execute" | "argumentsMessage"
> & {
  /** The generated message schema, e.g. `CreateNoteArgsSchema`. */
  arguments: Desc;
  /** Runs the tool locally with the decoded arguments. */
  execute?: (
    args: MessageShape<Desc>
  ) => Promise<string | ClientToolResult> | string | ClientToolResult;
};

/**
 * Builds a {@link ClientTool} from a proto arguments message: llmd generates
 * its schema from the message, and `execute` receives the typed message.
 */
export function protoTool<Desc extends DescMessage>(spec: ProtoToolSpec<Desc>): ClientTool {
  const { arguments: desc, execute, ...rest } = spec;
  return {
    ...rest,
    parameters: {},
    argumentsMessage: desc,
    ...(execute
      ? { execute: (args: Record<string, unknown>) => execute(decodeToolArgs(desc, args)) }
      : {}),
  };
}
