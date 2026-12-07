import { defineConfig, devices } from '@playwright/test';

const baseURL = 'http://127.0.0.1:18090';
export const adminURL = 'http://127.0.0.1:18091';

export default defineConfig({
  testDir: './tests',
  // One backend with shared runs: specs reset it and run serially.
  fullyParallel: false,
  workers: 1,
  forbidOnly: !!process.env.CI,
  retries: process.env.CI ? 2 : 0,
  reporter: process.env.CI ? [['list'], ['html', { open: 'never' }]] : 'list',
  use: { baseURL, trace: 'retain-on-failure' },
  projects: [
    { name: 'en', use: { ...devices['Desktop Chrome'], locale: 'en-US', colorScheme: 'light' } },
    { name: 'es', use: { ...devices['Desktop Chrome'], locale: 'es-AR', colorScheme: 'dark' } },
  ],
  webServer: {
    // cwd is the repo root so the Go module resolves.
    command: 'go run ./dashboard/e2e/fakeswarm -addr 127.0.0.1:18090 -admin 127.0.0.1:18091',
    cwd: '../..',
    url: `${adminURL}/state`,
    reuseExistingServer: !process.env.CI,
    timeout: 180_000,
  },
});
