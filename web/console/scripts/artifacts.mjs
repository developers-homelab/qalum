// Generated media, reports and visual baselines must never land in the repo.
import { dirname, isAbsolute, relative, resolve, sep } from 'node:path'
import { fileURLToPath } from 'node:url'
import { existsSync, realpathSync } from 'node:fs'

const repo = resolve(dirname(fileURLToPath(import.meta.url)), '../../..')
const configured = process.env.QALUM_ARTIFACTS_DIR
if (!configured) throw new Error('Set QALUM_ARTIFACTS_DIR to an output directory outside the repository.')
const output = resolve(configured)
const root = existsSync(output) ? realpathSync(output) : output
const inside = (parent, child) => { const p = relative(parent, child); return !p || (!isAbsolute(p) && p !== '..' && !p.startsWith(`..${sep}`)) }
if (inside(repo, root)) throw new Error('QALUM_ARTIFACTS_DIR must be outside the repository.')
export function artifactPath(...parts) {
  const target = resolve(root, ...parts)
  if (!inside(root, target)) throw new Error('Artifact path escapes QALUM_ARTIFACTS_DIR.')
  return target
}
