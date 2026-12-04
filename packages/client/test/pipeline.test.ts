/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 * SPDX-License-Identifier: Apache-2.0
 */

import { describe, expect, it } from 'vitest';
import { createRouterTransport } from '@connectrpc/connect';
import { PipelineService, RunStatus } from '../src/gen/pipeline/v1/pipeline_pb.js';
import { createPipelineClient, pipelineCallOptions } from '../src/index.js';

describe('createPipelineClient', () => {
  it('issues StartRun over the transport with scope metadata', async () => {
    const seen: { name: string; tenant: string | null }[] = [];
    const transport = createRouterTransport(({ service }) => {
      service(PipelineService, {
        startRun: (req, ctx) => {
          seen.push({
            name: req.definition?.name ?? '',
            tenant: ctx.requestHeader.get('llmd-tenant-id'),
          });
          return { run: { runId: 'run-1', status: RunStatus.RUNNING } };
        },
      });
    });
    const client = createPipelineClient(transport);
    const res = await client.startRun(
      { definition: { name: 'p', steps: [{ name: 'a', prompt: 'x' }] } },
      pipelineCallOptions({ tenantId: 't1' }),
    );
    expect(res.run?.runId).toBe('run-1');
    expect(res.run?.status).toBe(RunStatus.RUNNING);
    expect(seen).toEqual([{ name: 'p', tenant: 't1' }]);
  });
});
