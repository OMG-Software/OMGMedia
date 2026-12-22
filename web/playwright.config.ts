import { defineConfig, devices } from '@playwright/test';

const everywhere = !!process.env.CI;

export default defineConfig({
  testDir: 'e2e',
  fullyParallel: true,
  timeout: everywhere ? 90_000 : 30_000,
  workers: 4,
  forbidOnly: everywhere,
  retries: everywhere ? 1 : 0,
  reporter: everywhere ? [['github'], ['list']] : 'list',
  use: { trace: 'retain-on-failure' },
  projects: [
    { name: 'chromium', use: devices['Desktop Chrome'] },
    { name: 'phone', use: devices['Pixel 7'] },
    // Elsewhere, only run what's likely to be installed.
    ...(everywhere
      ? [
          { name: 'firefox', use: devices['Desktop Firefox'] },
          { name: 'webkit', use: devices['Desktop Safari'] },
        ]
      : []),
  ],
});
