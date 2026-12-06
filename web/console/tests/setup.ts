import { fork } from 'node:child_process'
import { fileURLToPath } from 'node:url'

export default async function setup() {
  const child = fork(fileURLToPath(new URL('../scripts/test-server.mjs', import.meta.url)), ['--build'], {
    stdio: ['ignore', 'inherit', 'inherit', 'ipc'], windowsHide: true,
    env: { ...process.env, QALUM_TEST_PORT: process.env.QALUM_TEST_PORT || '4186' },
  })
  try {
    await new Promise<void>((resolve, reject) => {
      const timer = setTimeout(() => reject(new Error('Console test server did not start within 60 seconds')), 60_000)
      const clear = () => clearTimeout(timer)
      child.once('error', (error) => { clear(); reject(error) })
      child.once('exit', (code) => { clear(); reject(new Error(`Console test server exited: ${code}`)) })
      child.once('message', (message) => { if (message === 'ready') { clear(); resolve() } })
    })
  } catch (error) { child.kill(); throw error }
  return async () => {
    if (child.exitCode !== null) return
    await new Promise<void>((resolve) => {
      const timer = setTimeout(() => child.kill(), 5000)
      child.once('exit', () => { clearTimeout(timer); resolve() })
      child.send('shutdown')
    })
  }
}
