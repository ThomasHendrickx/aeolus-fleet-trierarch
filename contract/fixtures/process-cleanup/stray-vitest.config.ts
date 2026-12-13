import { defineConfig } from 'vitest/config';

export default defineConfig({
  test: {
    include: ['contract/fixtures/process-cleanup/stray-fixture.ts'],
    testTimeout: 5_000,
    hookTimeout: 60_000,
  },
});
