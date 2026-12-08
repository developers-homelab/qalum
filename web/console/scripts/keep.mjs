// keep.mjs restores the marker file the embed directory needs (CN-071).
//
// Vite empties its output directory on every build, which would delete the one
// committed file in internal/server/transport/console/assets/dist and leave `git status` dirty
// for anyone who builds the frontend. The marker is what keeps `go build ./...`
// working with no Node toolchain present, so it has to survive the build that
// replaces everything around it.

import { mkdirSync, writeFileSync } from 'node:fs'
import { dirname } from 'node:path'
import { fileURLToPath } from 'node:url'

const marker = fileURLToPath(new URL('../../../internal/server/transport/console/assets/dist/.gitkeep', import.meta.url))
const text = '# Build output goes here. Only this file is committed -- see assets.go (CN-071).\n'

mkdirSync(dirname(marker), { recursive: true })
writeFileSync(marker, text)
console.log('restored', marker)
