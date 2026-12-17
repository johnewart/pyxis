/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 * SPDX-License-Identifier: Apache-2.0
 */

/**
 * A TS tool declares its arguments as a proto message: registration sends the
 * message's descriptor set (llmd generates the schema), and execute receives
 * the decoded message, with the short enum values the model sends mapped back.
 */
import { describe, expect, it } from 'vitest';
import { fromBinary } from '@bufbuild/protobuf';
import { FileDescriptorSetSchema } from '@bufbuild/protobuf/wkt';
import { clientToolToRegisterProto } from '../src/llm.js';
import { protoTool, decodeToolArgs } from '../src/protoTool.js';
import {
  AskUserArgsSchema,
  AskUserKindArg,
  UpdateTodoArgsSchema,
  TodoStatusArg,
} from '../src/gen/llmv1/session_tool_args_pb.js';

describe('protoTool', () => {
  it('registers the message descriptor instead of a schema string', () => {
    const def = clientToolToRegisterProto(
      protoTool({ name: 'update_todo', description: 'Update a todo.', arguments: UpdateTodoArgsSchema })
    );
    expect(def.parametersSchemaJson).toBe('');
    expect(def.argumentsMessage?.messageName).toBe('llm.v1.UpdateTodoArgs');
    const set = fromBinary(FileDescriptorSetSchema, def.argumentsMessage!.fileDescriptorSet);
    const names = set.file.map((f) => f.name);
    // The file and everything it imports, dependencies first.
    expect(names).toContain('llmv1/tool_args.proto');
    expect(names).toContain('google/protobuf/descriptor.proto');
    expect(names[names.length - 1]).toBe('llmv1/session_tool_args.proto');
  });

  it('gives execute the typed message, mapping short enum values', async () => {
    let got: unknown;
    const tool = protoTool({
      name: 'ask_user',
      description: 'Ask.',
      arguments: AskUserArgsSchema,
      execute: (a) => {
        got = a;
        return 'ok';
      },
    });
    await tool.execute!({ title: 'Q', type: 'choice', options: [{ label: 'A' }], allow_multiple: true });
    const a = got as ReturnType<typeof decodeToolArgs<typeof AskUserArgsSchema>>;
    expect(a.title).toBe('Q');
    expect(a.type).toBe(AskUserKindArg.CHOICE);
    expect(a.allowMultiple).toBe(true);
    expect(a.options[0]?.label).toBe('A');
  });

  it('rejects fields the message does not have', () => {
    expect(() => decodeToolArgs(UpdateTodoArgsSchema, { id: 't', extra: 1 })).toThrow();
    expect(decodeToolArgs(UpdateTodoArgsSchema, { id: 't', status: 'in_progress' }).status).toBe(
      TodoStatusArg.IN_PROGRESS
    );
  });
});
