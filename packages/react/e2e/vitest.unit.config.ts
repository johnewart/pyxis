import { defineConfig } from 'vitest/config';
import base from './vitest.config';

// The jsdom unit subset (`test:unit`). Same resolution and setup as the e2e
// config, but without its globalSetup: these files never talk to llmd, so
// they must not need the llmd binary (the CI unit job has no Go).
// (Spread rather than mergeConfig, which would concatenate globalSetup.)
export default defineConfig({
  ...base,
  test: { ...base.test, globalSetup: [] },
});
