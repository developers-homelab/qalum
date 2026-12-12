import { defineConfig } from '@playwright/test'
import { artifactPath } from './scripts/artifacts.mjs'

export default defineConfig({
  testDir: './tests',
  outputDir: artifactPath('test-results'),
  snapshotPathTemplate: artifactPath('visual-baselines', '{testFilePath}-snapshots', '{arg}{-platform}{ext}'),
  updateSnapshots: 'none',
  timeout: 30_000,
  expect: { timeout: 6_000 },
  fullyParallel: true,
  workers: process.env.CI ? 2 : 3,
  forbidOnly: !!process.env.CI,
  retries: process.env.CI ? 1 : 0,
  reporter: [['list'], ['html', { open: 'never', outputFolder: artifactPath('playwright-report') }]],
  globalSetup: './tests/setup.ts',
  use: {
    baseURL: `http://127.0.0.1:${process.env.QALUM_TEST_PORT || '4186'}`,
    browserName: 'chromium',
    channel: process.env.QALUM_BROWSER_CHANNEL || undefined,
    viewport: { width: 1440, height: 1000 },
    locale: 'en-US',
    timezoneId: 'Asia/Taipei',
    reducedMotion: 'reduce',
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
  },
})
