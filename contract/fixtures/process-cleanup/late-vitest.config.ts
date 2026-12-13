import { defineConfig } from 'vitest/config';

export default defineConfig({
  test: {
    include: ['contract/fixtures/process-cleanup/late-fixture.ts'],
    testTimeout: 2_000,
    hookTimeout: 60_000,
  },
});
