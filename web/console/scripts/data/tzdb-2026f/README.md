# Timezone display coordinates

Public-domain IANA tzdb 2026f sources, retrieved 2026-11-09:

- [zone.tab](https://data.iana.org/time-zones/tzdb-2026f/zone.tab)
- [backward](https://data.iana.org/time-zones/tzdb-2026f/backward)

Run `node scripts/build-timezones.mjs` from `web/console` to regenerate
`src/timezone-points.json` and the marked block in `public/appearance-init.js`.
The table includes principal location coordinates, historical aliases and
equatorial display points for fixed-offset `Etc/GMT` zones. It supplies local
scenery coordinates, never the device's physical position. Only the bootstrap
transmits the table; the main application reuses that in-memory local data.
