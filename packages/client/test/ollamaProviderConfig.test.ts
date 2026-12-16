import { describe, expect, it } from 'vitest';
import { createRouterTransport } from '@connectrpc/connect';
import { LlmdClient } from '../src/llm.js';
import { LlmService, LlmProviderType } from '../src/gen/llmv1/llm_pb.js';

describe('Ollama provider config', () => {
  it('sends numCtx on register and reads it back', async () => {
    let sentNumCtx: number | undefined;
    const transport = createRouterTransport(({ service }) => {
      service(LlmService, {
        registerLlmProvider: (req) => {
          if (req.config.case === 'ollama') sentNumCtx = req.config.value.numCtx;
          return {};
        },
        getLlmProviderConfig: () => ({
          providerId: 'local',
          type: LlmProviderType.OLLAMA,
          config: { case: 'ollama', value: { baseUrl: 'http://127.0.0.1:11434', defaultModel: 'qwen3:14b', numCtx: 16384 } },
        }),
      });
    });
    const client = new LlmdClient({ transport, tenantId: 'tenant-test' });

    await client.registerProvider('local', { type: 'ollama', defaultModel: 'qwen3:14b', numCtx: 16384 });
    expect(sentNumCtx).toBe(16384);

    const cfg = await client.getProviderConfig('local');
    expect(cfg).toMatchObject({ type: 'ollama', defaultModel: 'qwen3:14b', numCtx: 16384 });
  });

  it('leaves numCtx unset when not given', async () => {
    let sentNumCtx: number | undefined = -1;
    const transport = createRouterTransport(({ service }) => {
      service(LlmService, {
        registerLlmProvider: (req) => {
          if (req.config.case === 'ollama') sentNumCtx = req.config.value.numCtx;
          return {};
        },
      });
    });
    await new LlmdClient({ transport, tenantId: 't' }).registerProvider('local', { type: 'ollama' });
    expect(sentNumCtx).toBeUndefined();
  });
});
