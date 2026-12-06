# Console browser acceptance

All generated screenshots, visual baselines and reports must stay outside this repository. Set `QALUM_ARTIFACTS_DIR` to an explicit external directory before running tests. The tools reject a missing value or a repository-local directory.

Run from `web/console` after installing the locked packages and Playwright Chromium:

    $env:QALUM_ARTIFACTS_DIR = 'C:\Temp\qalum-artifacts'
    npm run test:e2e

The suite builds the production bundle with the production CSP and local API fixtures. `QALUM_TEST_PORT` selects the local port (default `4186`). Test output and HTML reports go to `test-results/` and `playwright-report/` under the external artifact directory.

Visual baselines live externally at `visual-baselines/{test-file}-snapshots/`. Never add generated PNGs or reports to a commit.

The tests cover the four-time Qalum theme (`dawn`, `day`, `dusk`, `night`), Taiwanese pangolin burrow illustration layers, responsive layouts, three languages (`en`, `zh-TW`, `ja`), keyboard/focus behavior, WCAG 2.2 AA accessibility, API flows, geolocation races and manual coordinates, IANA timezone solar initialization, reduced motion and background tab pauses.

Regenerate the local timezone table with `node scripts/build-timezones.mjs`. Its pinned public-domain inputs live under `scripts/data/tzdb-2026f`; the generated JSON and bootstrap script are application assets.
