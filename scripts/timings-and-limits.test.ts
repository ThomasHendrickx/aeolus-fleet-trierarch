import { readFileSync } from 'node:fs';
import { expect, it } from 'vitest';

it("documents the cloud trierarch's windows and caps with the constants that set them", () => {
  const [trierarch = ''] = readFileSync(new URL('../docs/timings-and-limits.md', import.meta.url), 'utf8').split('\n## The aeolus-fleet plugin\n');
  const pass = readFileSync(new URL('../go/internal/cloud/pass.go', import.meta.url), 'utf8');
  const configuration = readFileSync(new URL('../go/internal/cloud/configuration.go', import.meta.url), 'utf8');
  expect(pass).toContain('RegisterWindow = 10 * time.Minute');
  expect(pass).toContain('WakeWindow = 10 * time.Minute');
  expect(pass).toContain('SignInInterval = time.Minute');
  expect(configuration).toContain('const InitialShips = 10');
  expect(trierarch).toMatch(/\| 10 minutes \| [^|]*cloud session has to register[^|]* \| [^|]*`RegisterWindow`/);
  expect(trierarch).toMatch(/\| 10 minutes \| [^|]*wake of a cloud session[^|]* \| [^|]*`WakeWindow`/);
  expect(trierarch).toMatch(/\| 1 minute \| [^|]*signed in to claude\.ai[^|]* \| [^|]*`SignInInterval`/);
  expect(trierarch).toMatch(/\| 10 ships [^|]*\| [^|]*cloud trierarch[^|]* \| [^|]*`InitialShips`/);
});

it('documents the hold event log only under trierarch timings and limits', () => {
  const timings = readFileSync(new URL('../docs/timings-and-limits.md', import.meta.url), 'utf8');
  const [trierarch, plugin] = timings.split('\n## The aeolus-fleet plugin\n');
  expect(trierarch).toContain('`eventLogLimit`');
  expect(plugin).toBeDefined();
  expect(plugin).not.toContain('`eventLogLimit`');
});
