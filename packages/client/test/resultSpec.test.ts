/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 * SPDX-License-Identifier: Apache-2.0
 */

import { describe, expect, it } from 'vitest';
import { create } from '@bufbuild/protobuf';
import {
  resultSpecFromMessage,
  decodeTurnResult,
  TurnResultInvalidError,
  TurnResultNotSubmittedError,
  TurnResultCanceledError,
} from '../src/resultSpec.js';
import { ConversationEventType } from '../src/events.js';
import {
  ResultSpecSchema,
  TurnResultFailure,
  TurnResultSchema,
} from '../src/gen/llmv1/llm_pb.js';

describe('resultSpecFromMessage', () => {
  it('builds a JSON schema from a message descriptor', () => {
    const spec = resultSpecFromMessage(ResultSpecSchema, { maxCorrections: 2 });
    expect(spec.name).toBe('ResultSpec');
    expect(spec.maxCorrections).toBe(2);
    const schema = JSON.parse(spec.jsonSchema);
    expect(schema.type).toBe('object');
    expect(schema.properties.jsonSchema).toEqual({ type: 'string' });
    expect(schema.properties.maxCorrections).toEqual({ type: 'integer' });
  });
});

describe('decodeTurnResult', () => {
  it('decodes a proto TurnResult json outcome into the message', () => {
    const frame = create(TurnResultSchema, {
      outcome: {
        case: 'json',
        value: JSON.stringify({ jsonSchema: '{}', name: 'x', maxCorrections: 3 }),
      },
    });
    const msg = decodeTurnResult(frame, ResultSpecSchema);
    expect(msg.name).toBe('x');
    expect(msg.maxCorrections).toBe(3);
  });

  it('decodes a conversation event', () => {
    const msg = decodeTurnResult(
      { type: ConversationEventType.TurnResult, json: '{"name":"y"}' },
      ResultSpecSchema
    );
    expect(msg.name).toBe('y');
  });

  it('throws typed errors for each failure', () => {
    const f = (failure: TurnResultFailure, errs: string[] = []) =>
      create(TurnResultSchema, {
        outcome: { case: 'failure', value: failure },
        lastErrors: { errors: errs },
      });
    expect(() =>
      decodeTurnResult(f(TurnResultFailure.NOT_SUBMITTED), ResultSpecSchema)
    ).toThrow(TurnResultNotSubmittedError);
    expect(() =>
      decodeTurnResult(f(TurnResultFailure.CANCELED), ResultSpecSchema)
    ).toThrow(TurnResultCanceledError);
    try {
      decodeTurnResult(f(TurnResultFailure.INVALID, ['bad field']), ResultSpecSchema);
      expect.unreachable();
    } catch (e) {
      expect(e).toBeInstanceOf(TurnResultInvalidError);
      expect((e as TurnResultInvalidError).kind).toBe('INVALID');
      expect((e as TurnResultInvalidError).lastErrors).toEqual(['bad field']);
    }
  });

  it('throws INVALID for JSON that does not match the message', () => {
    expect(() =>
      decodeTurnResult(
        { type: ConversationEventType.TurnResult, json: '{"nope":1}' },
        ResultSpecSchema
      )
    ).toThrow(TurnResultInvalidError);
  });
});
