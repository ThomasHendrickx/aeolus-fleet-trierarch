import { fileURLToPath } from 'node:url';

import { defineConfig } from 'vitest/config';

export default defineConfig({
  test: {
    include: ['contract/fixtures/process-cleanup/killed-fixture.ts'],
    // The run's folders and its watch, as every project of the repository's own run has them.
    globalSetup: [fileURLToPath(new URL('../../../scripts/support/test-folders.global-setup.ts', import.meta.url))],
    testTimeout: 180_000,
  },
});
