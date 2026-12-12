import { test, expect, type Locator, type Page } from '@playwright/test'
import AxeBuilder from '@axe-core/playwright'
import { adminPermissions, mockConsole, noPageOverflow, readerPermissions, userPermissions } from './fixtures'

// access.spec.ts covers 存取管理: one menu entry over the accounts, the
// sign-ups awaiting approval (AUTH-054), the roles and every permission
// (AUTH-070..AUTH-074), and the role changes in the audit trail. Each tab is
// its own path and appears to whoever holds its permission.

async function axe(page: Page) {
  const result = await new AxeBuilder({ page }).include('main').withTags(['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa']).analyze()
  expect(result.violations, JSON.stringify(result.violations, null, 2)).toEqual([])
}

/** A tab by its label; a count after the label is part of its name. */
const tab = (page: Page, name: string) => page.getByRole('tab', { name: new RegExp(`^${name}\\b`) })
const entry = (page: Page) => page.locator('nav').getByRole('link', { name: /^Users & access/ })

test('the access entry opens users and its queue shortcut opens approvals', async ({ page }) => {
  await mockConsole(page)
  await page.goto('/console/overview')
  const nav = page.locator('nav')
  for (const name of ['Users', 'Approvals', 'Roles and permissions']) {
    await expect(nav.getByRole('link', { name, exact: true })).toHaveCount(0)
  }
  // The queue's size is on the entry, so a sign-up is seen from any page.
  const queue = nav.getByRole('link', { name: '1 awaiting approval', exact: true })
  await expect(queue).toContainText('1')
  await queue.click()
  await expect(page).toHaveURL(/\/console\/access\/pending$/)
  await entry(page).click()
  await expect(page).toHaveURL(/\/console\/access\/users$/)
  await expect(page.getByRole('heading', { name: 'Users & access', level: 1 })).toBeVisible()
  await expect(page.locator('.app-bar')).toContainText('Administration')
  for (const name of ['Users', 'Approvals', 'Roles', 'Permissions', 'Changes']) await expect(tab(page, name)).toBeVisible()
  await expect(tab(page, 'Users')).toHaveAttribute('aria-selected', 'true')
  await expect(tab(page, 'Approvals')).toHaveAccessibleName(/1 awaiting approval/)
  // Every tab marks the one entry.
  await tab(page, 'Permissions').click()
  await expect(entry(page)).toHaveAttribute('aria-current', 'page')
  await axe(page)
})

test('the tabs move with the arrow keys, each tab its own address, focus staying on the tab', async ({ page }) => {
  await mockConsole(page)
  await page.goto('/console/access/users')
  await tab(page, 'Users').focus()
  await page.keyboard.press('ArrowRight')
  await expect(tab(page, 'Approvals')).toHaveAttribute('aria-selected', 'true')
  await expect(tab(page, 'Approvals')).toBeFocused()
  await expect(page).toHaveURL(/\/access\/pending$/)
  await page.keyboard.press('End')
  await expect(tab(page, 'Changes')).toHaveAttribute('aria-selected', 'true')
  await expect(page).toHaveURL(/\/access\/changes$/)
  await page.keyboard.press('Home')
  await expect(tab(page, 'Users')).toHaveAttribute('aria-selected', 'true')
  await expect(tab(page, 'Users')).toBeFocused()
})

test('each tab is there for its own permission, and its address for nobody else', async ({ page }) => {
  // users:approve alone: the queue, nothing else.
  await mockConsole(page, { permissions: [...userPermissions, 'users:approve'] })
  await page.goto('/console/overview')
  await entry(page).click()
  await expect(page).toHaveURL(/\/access\/pending$/)
  await expect(page.getByRole('tab')).toHaveCount(1)
  await page.goto('/console/access/users')
  await expect(page).toHaveURL(/\/console\/mine$/)
})

test('without audit:read the changes tab is not offered', async ({ page }) => {
  await mockConsole(page, { permissions: adminPermissions.filter((p) => p !== 'audit:read') })
  await page.goto('/console/access/roles')
  await expect(tab(page, 'Changes')).toHaveCount(0)
  await page.goto('/console/access/changes')
  await expect(page).toHaveURL(/\/console\/mine$/)
})

test('an ordinary account has no entry and no address into the area', async ({ page }) => {
  await mockConsole(page, { permissions: userPermissions })
  await page.goto('/console/overview')
  await expect(entry(page)).toHaveCount(0)
  for (const path of ['access', 'access/users', 'access/pending', 'access/roles']) {
    await page.goto(`/console/${path}`)
    await expect(page).toHaveURL(/\/console\/mine$/)
  }
})

// --- users ---

test('users: one list, searched and filtered by the server, the filters kept in the address', async ({ page }) => {
  const state = await mockConsole(page)
  await page.goto('/console/access/users')
  const list = page.getByRole('table', { name: 'Users' })
  await expect(list.getByRole('link', { name: 'Alex Rivera', exact: true })).toBeVisible()
  await expect(list).toContainText('user')
  await page.getByRole('searchbox', { name: 'Search name or account…' }).fill('ale')
  await expect.poll(() => state.calls.some((c) => c.startsWith('GET /admin/users') && c.includes('q=ale'))).toBeTruthy()
  await page.getByLabel('All roles').selectOption('user')
  await expect.poll(() => state.calls.some((c) => c.startsWith('GET /admin/users') && c.includes('role=user'))).toBeTruthy()
  await page.locator('#users-status-filter').selectOption('pending_approval')
  await expect.poll(() => state.calls.some((c) => c.startsWith('GET /admin/users') && c.includes('status=pending_approval'))).toBeTruthy()
  await expect(page).toHaveURL(/q=ale/)
  await expect(page).toHaveURL(/role=user/)
  await expect(page).toHaveURL(/status=pending_approval/)
  await axe(page)
})

test('users: a row carries no actions; the account\'s page does, and its way back keeps the filter', async ({ page }) => {
  await mockConsole(page)
  await page.goto('/console/access/users?role=user')
  const list = page.getByRole('table', { name: 'Users' })
  for (const name of ['Suspend', 'Make admin', 'Delete']) await expect(list.getByRole('button', { name, exact: true })).toHaveCount(0)
  await list.getByRole('link', { name: 'Alex Rivera', exact: true }).click()
  await expect(page).toHaveURL(/\/access\/users\/person-2$/)
  await expect(page.getByRole('heading', { name: 'Alex Rivera', level: 2 })).toBeFocused()
  await expect(tab(page, 'Users')).toHaveAttribute('aria-selected', 'true')
  await page.getByRole('link', { name: 'All users', exact: true }).click()
  await expect(page).toHaveURL(/\/access\/users\?role=user$/)
})

test('users: checking a role assigns it, the box following the server\'s answer', async ({ page }) => {
  const state = await mockConsole(page)
  await page.goto('/console/access/users/person-2')
  const roles = page.getByRole('group', { name: 'Assigned roles' })
  await expect(roles.getByRole('checkbox', { name: 'user — Alex Rivera' })).toBeChecked()
  await expect(roles.getByRole('checkbox', { name: 'admin — Alex Rivera' })).not.toBeChecked()
  await expect(page.getByRole('region', { name: /Effective permissions/ })).toContainText('From the User role')
  await roles.getByRole('checkbox', { name: 'admin — Alex Rivera' }).click()
  await expect.poll(() => state.calls).toContain('POST /admin/users/person-2/roles')
  expect(state.bodies.get('POST /admin/users/person-2/roles')).toEqual({ role: 'admin' })
  // With the role list there, the admin flag is not a second control for it.
  await expect(page.getByRole('button', { name: 'Make admin', exact: true })).toHaveCount(0)
  await axe(page)
})

test('users: refusing to remove the last administrator is said, and the box stays', async ({ page }) => {
  await mockConsole(page)
  await page.route('**/admin/users/person-2/roles/user', (route) => route.fulfill({ status: 409, json: { error: 'conflict', message: 'refusing to remove the user role from the last active administrator' } }))
  await page.goto('/console/access/users/person-2')
  const user = page.getByRole('checkbox', { name: 'user — Alex Rivera' })
  await user.click()
  await expect(page.getByText('refusing to remove the user role from the last active administrator')).toBeVisible()
  await expect(user).toBeChecked()
})

test('users: an account awaiting approval offers approval, never Suspend or Resume', async ({ page }) => {
  await mockConsole(page)
  await page.route('**/v1/console/admin/users/person-2', (route) => route.request().method() === 'GET'
    ? route.fulfill({ json: { principal: { id: 'person-2', issuer: 'local', subject: 'alex', display_name: 'Alex Rivera', roles: [], status: 'pending_approval' }, devices: 0, revoked_devices: 0, api_keys: 0, revoked_api_keys: 0, live_connections: 0, sessions: 0 } })
    : route.fallback())
  await page.goto('/console/access/users/person-2')
  await expect(page.getByText('awaiting approval', { exact: true }).first()).toBeVisible()
  await expect(page.getByRole('link', { name: 'Approvals', exact: true })).toBeVisible()
  for (const name of ['Suspend', 'Resume']) await expect(page.getByRole('button', { name, exact: true })).toHaveCount(0)
})

test('users: read-only permissions show the account and nothing that changes it', async ({ page }) => {
  await mockConsole(page, { permissions: readerPermissions })
  await page.goto('/console/access/users/person-2')
  await expect(page.getByRole('heading', { name: 'Alex Rivera', level: 2 })).toBeVisible()
  for (const name of ['Edit', 'Suspend', 'Resume', 'Make admin', 'Remove admin', 'Delete']) {
    await expect(page.getByRole('button', { name, exact: true })).toHaveCount(0)
  }
  await expect(page.getByRole('checkbox')).toHaveCount(0)
})

test('users: a permission is granted straight to an account, beside its roles', async ({ page }) => {
  const state = await mockConsole(page, { permissions: [...adminPermissions, 'users.permissions:write'] })
  await page.goto('/console/access/users/person-2')
  const direct = page.getByRole('group', { name: 'Granted to this account' })
  await expect(direct).toBeVisible()
  // From the user role, not from the account itself.
  await expect(direct.getByRole('checkbox', { name: 'View own tunnels for Alex Rivera' })).not.toBeChecked()
  await expect(direct).toContainText('Also from: User')
  await direct.getByRole('checkbox', { name: 'Read the audit trail for Alex Rivera' }).click()
  await expect(page.getByText('Read the audit trail granted to Alex Rivera.', { exact: true })).toBeVisible()
  expect(state.calls).toContain('PUT /admin/permission-grants?provider=user&key=person-2')
  expect(state.bodies.get('PUT /admin/permission-grants')).toEqual({ permissions: [{ name: 'audit:read', granted: true }] })
  await expect(direct.getByRole('checkbox', { name: 'Read the audit trail for Alex Rivera' })).toBeChecked()
})

test('users: a user that no longer exists says so', async ({ page }) => {
  await mockConsole(page)
  await page.route('**/v1/console/admin/users/gone', (route) => route.fulfill({ status: 404, json: { error: 'not_found', message: 'user not found' } }))
  await page.goto('/console/access/users/gone')
  await expect(page.getByText('This user no longer exists.', { exact: true })).toBeVisible()
})

// --- approvals ---

test('approvals: the queue is a tab, its size on the tab, refreshed from the toolbar', async ({ page }) => {
  const state = await mockConsole(page)
  await page.goto('/console/access/pending')
  await expect(page.getByRole('table', { name: 'Accounts awaiting approval' })).toContainText('Alex Rivera')
  await expect(page.getByText('1 awaiting approval', { exact: true }).first()).toBeVisible()
  await page.getByRole('button', { name: 'Refresh', exact: true }).click()
  await expect.poll(() => state.calls.filter((c) => c.startsWith('GET /admin/users/pending')).length).toBeGreaterThan(1)
  await axe(page)
})

test('approvals: an empty queue says so', async ({ page }) => {
  await mockConsole(page, { empty: true })
  await page.goto('/console/access/pending')
  await expect(page.getByText('Nothing is waiting for approval.', { exact: true })).toBeVisible()
  await expect(entry(page)).not.toContainText(/\d/)
})

// --- roles ---

test('roles: one full-width list; a role opens its own page with every permission and who holds it', async ({ page }) => {
  const state = await mockConsole(page)
  await page.goto('/console/access/roles')
  const list = page.getByRole('table', { name: 'Roles' })
  const userRow = list.getByRole('row', { name: /^User\b/ })
  await expect(userRow).toContainText(String(userPermissions.length))
  // No boxes beside the list: the list is the page's width.
  await expect(page.locator('.panel')).toHaveCount(0)
  await userRow.getByRole('link', { name: 'User', exact: true }).click()
  await expect(page).toHaveURL(/\/access\/roles\/user$/)
  await expect(tab(page, 'Roles')).toHaveAttribute('aria-selected', 'true')
  await expect(page.getByRole('heading', { name: 'User', exact: true, level: 2 })).toBeVisible()
  const table = page.getByRole('table', { name: 'Included permissions' })
  await expect(table.getByRole('rowheader', { name: /Tunnels\s+2 \/ 4/ })).toBeVisible()
  await expect(table).toContainText('View own tunnels')
  await expect(table.getByRole('img', { name: 'user: included' }).first()).toBeVisible()
  // Read-only, it starts at what the role includes; every permission is one box away.
  await expect(table).not.toContainText('tunnels:read.any')
  await page.getByLabel('Only the permissions it includes').uncheck()
  await expect(table).toContainText('tunnels:read.any')
  await expect(table.getByRole('img', { name: 'user: not included' }).first()).toBeVisible()
  await page.getByRole('searchbox', { name: 'Search this role\'s permissions…' }).fill('api')
  await expect(table).not.toContainText('View own tunnels')
  await expect(table).toContainText('Create API keys')
  // Its holders, each opening the account's page.
  await expect.poll(() => state.calls.some((c) => c.startsWith('GET /admin/users?role=user'))).toBeTruthy()
  await expect(page.getByRole('table', { name: 'Assigned users' }).getByRole('link', { name: 'Alex Rivera' })).toBeVisible()
  await axe(page)
  await page.getByRole('link', { name: 'List them in Users' }).click()
  await expect(page).toHaveURL(/\/access\/users\?role=user$/)
  await expect(page.getByLabel('All roles')).toHaveValue('user')
})

const granter = [...adminPermissions, 'roles.permissions:write', 'users.permissions:write']
const roleWriter = [...adminPermissions, 'roles:write']

test('roles: a role\'s permissions are checked on its page, a family moving together', async ({ page }) => {
  const state = await mockConsole(page, { permissions: granter })
  await page.goto('/console/access/roles/user')
  await expect(page.getByText(/Check to grant a permission to this role/)).toBeVisible()
  const read = page.getByRole('checkbox', { name: 'View own tunnels for user', exact: true })
  await expect(read).toBeChecked()
  await read.click()
  await expect(page.getByText('View own tunnels revoked from User.', { exact: true })).toBeVisible()
  // Revoking the parent takes the permission under it along.
  expect(state.bodies.get('PUT /admin/permission-grants')).toEqual({
    permissions: [{ name: 'tunnels:read', granted: false }, { name: 'tunnels:close', granted: false }],
  })
  await expect(read).not.toBeChecked()
  // Granting the child brings the parent back.
  await page.getByRole('checkbox', { name: 'Close own tunnels for user', exact: true }).click()
  expect(state.bodies.get('PUT /admin/permission-grants')).toEqual({
    permissions: [{ name: 'tunnels:close', granted: true }, { name: 'tunnels:read', granted: true }],
  })
  await expect(read).toBeChecked()
  await axe(page)
})

test('roles: a custom role is created from the header, renamed and deleted; a built-in one offers neither', async ({ page }) => {
  const state = await mockConsole(page, { permissions: roleWriter })
  // Built-in roles cannot be changed, so they offer no edit or delete.
  await page.goto('/console/access/roles/admin')
  await expect(page.getByRole('heading', { name: 'Administrator', level: 2 })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Edit', exact: true })).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Delete', exact: true })).toHaveCount(0)
  await expect(page.getByText('Built-in roles cannot be renamed or deleted.', { exact: true })).toBeVisible()

  // The tab's action is in the page header, as every page's is; a new role opens its page.
  await page.goto('/console/access/roles')
  await page.locator('.page-head').getByRole('button', { name: 'New role', exact: true }).click()
  const create = page.getByRole('form', { name: 'New role' })
  await create.getByLabel('Name').fill('  auditors ')
  await create.getByLabel('Description').fill('Reads the trail')
  await create.getByRole('button', { name: 'Create', exact: true }).click()
  expect(state.bodies.get('POST /admin/roles')).toEqual({ name: 'auditors', description: 'Reads the trail' })
  await expect(page).toHaveURL(/\/access\/roles\/auditors$/)
  await expect(page.getByText('Role auditors created.', { exact: true })).toBeVisible()
  await expect(page.getByRole('heading', { name: 'auditors', exact: true, level: 2 })).toBeVisible()
  await expect(page.getByText('Reads the trail', { exact: true })).toBeVisible()
  await axe(page)

  // A taken name is the server's answer, shown as it is.
  await page.getByRole('link', { name: 'All roles', exact: true }).click()
  await page.getByRole('button', { name: 'New role', exact: true }).click()
  await page.getByRole('form', { name: 'New role' }).getByLabel('Name').fill('Admin')
  await page.getByRole('form', { name: 'New role' }).getByRole('button', { name: 'Create', exact: true }).click()
  await expect(page.getByText('a role named Admin already exists', { exact: true })).toBeVisible()
  await page.getByRole('form', { name: 'New role' }).getByRole('button', { name: 'Cancel', exact: true }).click()

  await page.getByRole('link', { name: 'auditors', exact: true }).click()
  await page.getByRole('button', { name: 'Edit', exact: true }).click()
  const edit = page.getByRole('form', { name: 'Edit role auditors' })
  await edit.getByLabel('Name').fill('reviewers')
  await edit.getByRole('button', { name: 'Save', exact: true }).click()
  expect(state.bodies.get('PATCH /admin/roles/auditors')).toEqual({ name: 'reviewers', description: 'Reads the trail' })
  await expect(page).toHaveURL(/\/access\/roles\/reviewers$/)
  await expect(page.getByText('Role reviewers saved.', { exact: true })).toBeVisible()

  await page.getByRole('button', { name: 'Delete', exact: true }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog).toContainText('Delete role reviewers?')
  await dialog.getByRole('button', { name: 'Delete', exact: true }).click()
  await expect.poll(() => state.calls.includes('DELETE /admin/roles/reviewers')).toBeTruthy()
  await expect(page).toHaveURL(/\/access\/roles$/)
  await expect(page.getByText('Role reviewers deleted.', { exact: true })).toBeVisible()
  await expect(page.getByRole('link', { name: 'reviewers' })).toHaveCount(0)
  await noPageOverflow(page)
})

test('roles: without roles:write nothing offers to create, change or delete a role', async ({ page }) => {
  await mockConsole(page)
  await page.goto('/console/access/roles')
  await expect(page.getByRole('button', { name: 'New role', exact: true })).toHaveCount(0)
  await page.goto('/console/access/roles/admin')
  await expect(page.getByRole('heading', { name: 'Administrator', exact: true, level: 2 })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Edit', exact: true })).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Delete', exact: true })).toHaveCount(0)
  await expect(page.getByRole('checkbox')).toHaveCount(1)
})
// --- permissions ---

test('permissions: every definition against every role, by group, with one in full', async ({ page }) => {
  await mockConsole(page)
  await page.goto('/console/access/permissions')
  const tree = page.getByRole('table', { name: 'Every one of the 32 permissions, by group' })
  // One table the page's width: no group list beside it, no details box after it.
  await expect(page.locator('.panel')).toHaveCount(0)
  // The first group is open; a closed one shows how many of it each role holds.
  await expect(tree).toContainText('View everyone\'s tunnels')
  await tree.getByRole('button', { name: /^Audit trail/ }).click()
  await expect(tree).toContainText('Read the audit trail')
  await page.getByRole('button', { name: /View everyone's tunnels/ }).click()
  await expect(page).toHaveURL(/permission=tunnels(%3A|:)read\.any/)
  const detail = page.getByRole('region', { name: /Permission details/ })
  await expect(detail).toContainText('List any user\'s tunnels and their details.')
  await expect(detail).toContainText('All users')
  await expect(detail).toContainText('Read')
  await expect(detail).toContainText('tunnels:read')
  await expect(detail).toContainText('also covers the holder\'s own resources')
  await page.getByRole('button', { name: 'Expand all' }).click()
  await expect(tree).toContainText('Change settings')
  await page.getByRole('searchbox', { name: 'Search permission code or description…' }).fill('remote:')
  await expect(tree).toContainText('Enable own remote devices')
  await expect(tree).not.toContainText('View own tunnels')
  await axe(page)
})

test('permissions: a role\'s permission is granted or revoked with its family', async ({ page }) => {
  const state = await mockConsole(page, { permissions: granter })
  await page.goto('/console/access/permissions')
  await expect(page.getByText(/Select a mark to grant a permission to a role/)).toBeVisible()
  const mark = page.getByRole('button', { name: 'View own tunnels for user', exact: true })
  await expect(mark).toHaveAttribute('aria-pressed', 'true')
  await mark.click()
  await expect(page.getByText('View own tunnels revoked from User.', { exact: true })).toBeVisible()
  // Revoking the parent takes the permission under it along.
  expect(state.bodies.get('PUT /admin/permission-grants')).toEqual({
    permissions: [{ name: 'tunnels:read', granted: false }, { name: 'tunnels:close', granted: false }],
  })
  await expect(mark).toHaveAttribute('aria-pressed', 'false')
  // Granting the child brings the parent back.
  await page.getByRole('button', { name: 'Close own tunnels for user', exact: true }).click()
  expect(state.bodies.get('PUT /admin/permission-grants')).toEqual({
    permissions: [{ name: 'tunnels:close', granted: true }, { name: 'tunnels:read', granted: true }],
  })
  await expect(mark).toHaveAttribute('aria-pressed', 'true')
  await axe(page)
})

test('permissions: without roles.permissions:write the marks only say what is held', async ({ page }) => {
  await mockConsole(page)
  await page.goto('/console/access/permissions')
  await expect(page.getByRole('button', { name: 'View own tunnels for user', exact: true })).toHaveCount(0)
  await expect(page.getByRole('img', { name: 'user: included' }).first()).toBeVisible()
})

// --- changes ---

test('changes: role assignments and removals from the trail, a claim\'s by the system', async ({ page }) => {
  const state = await mockConsole(page)
  await page.goto('/console/access/changes')
  await expect.poll(() => state.calls.some((c) => c.startsWith('GET /admin/audit/events') && c.includes('type=role_granted') && c.includes('type=role_revoked'))).toBeTruthy()
  const table = page.getByRole('table', { name: 'Changes' })
  await expect(table).toContainText('Role removed')
  await expect(table).toContainText('sign-in claim sync')
  await expect(page.locator('.panel')).toHaveCount(0)
  await page.getByRole('button', { name: /^Details of the change at/ }).first().click()
  const detail = page.getByRole('region', { name: /Change details/ })
  await expect(detail).toContainText('Removed the admin role from Alex Rivera')
  await expect(detail).toContainText('an administrator')
  await expect(detail.getByRole('link', { name: 'See the audit record' })).toHaveAttribute('href', /\/console\/audit\?type=role_revoked&principal=person-2&since=2026-11-23T06(%3A|:)32(%3A|:)18Z&until=2026-11-23T06(%3A|:)32(%3A|:)19Z/)
  await expect(page.getByRole('link', { name: 'Open the full audit trail' })).toHaveAttribute('href', /type=role_granted&type=role_revoked/)
  await axe(page)
})

test('changes: an account\'s page opens the trail narrowed to it', async ({ page }) => {
  const state = await mockConsole(page)
  await page.goto('/console/access/users/person-2')
  await page.getByRole('link', { name: 'See this user\'s changes' }).click()
  await expect(page).toHaveURL(/\/access\/changes\?user=person-2$/)
  await expect.poll(() => state.calls.some((c) => c.startsWith('GET /admin/audit/events') && c.includes('principal=person-2'))).toBeTruthy()
})

/** raggedLines lists the body cells that do not draw their row's line: every
 * cell has to reach the bottom of its row and carry the line under it, except
 * in the table's last row, which the frame closes. */
function raggedLines(table: Locator) {
  return table.evaluate((el) => {
    const rows = [...el.querySelectorAll('tbody tr')]
    const out: string[] = []
    rows.forEach((tr, i) => {
      const bottom = tr.getBoundingClientRect().bottom
      const want = i === rows.length - 1 ? '0px' : '1px'
      for (const cell of tr.children) {
        const at = cell.getBoundingClientRect().bottom
        const line = getComputedStyle(cell).borderBottomWidth
        if (Math.abs(at - bottom) > 0.5 || line !== want) {
          out.push(`row ${i} "${(cell.textContent ?? '').trim().slice(0, 24)}": ends at ${at} of ${bottom}, line ${line}, want ${want}`)
        }
      }
    })
    return out
  })
}

test('both tables draw each row\'s line across the whole row', async ({ page }) => {
  await mockConsole(page)
  // Each group of the tree is its own tbody, so a closed group is the last
  // row of one; the time of a change is two lines in one cell.
  await page.goto('/console/access/permissions')
  const tree = page.getByRole('table', { name: 'Every one of the 32 permissions, by group' })
  await expect(tree).toContainText('View everyone\'s tunnels')
  expect(await raggedLines(tree)).toEqual([])
  await page.goto('/console/access/changes')
  const changes = page.getByRole('table', { name: 'Changes' })
  await expect(changes).toContainText('Role removed')
  expect(await raggedLines(changes)).toEqual([])
})

test('the audit page takes its filter from the address', async ({ page }) => {
  const state = await mockConsole(page)
  await page.goto('/console/audit?type=role_granted&type=role_revoked&principal=person-2')
  await expect.poll(() => state.calls.some((c) => c.startsWith('GET /admin/audit/events') && c.includes('principal=person-2') && c.includes('type=role_granted&type=role_revoked'))).toBeTruthy()
  await expect(page.getByLabel('Event type')).toHaveValue('role_granted, role_revoked')
})

const paths = ['users', 'users/person-2', 'pending', 'roles', 'roles/admin', 'permissions', 'changes']

for (const width of [390, 720, 768, 1440]) {
  test(`every tab fits ${width}px without sideways scrolling`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 })
    await mockConsole(page)
    for (const path of paths) {
      await page.goto(`/console/access/${path}`)
      await expect(page.locator('[role="tabpanel"]')).toBeVisible()
      await expect(page.getByText('Loading…', { exact: true })).toHaveCount(0)
      await noPageOverflow(page)
    }
  })
}

for (const locale of ['zh-TW', 'ja'] as const) {
  test(`the area reads in ${locale} with nothing left in English keys`, async ({ page }) => {
    await page.addInitScript((l) => localStorage.setItem('qalum.console.locale', l), locale)
    await mockConsole(page)
    for (const path of paths) {
      await page.goto(`/console/access/${path}`)
      await expect(page.locator('[role="tabpanel"]')).toBeVisible()
      // A key with no text renders as its own name: camelCase in the page.
      const text = await page.locator('main').innerText()
      expect(text).not.toMatch(/\b(access|roles|perms|changes|grants|users|pending)[A-Z][A-Za-z]+\b/)
    }
    await page.goto('/console/access/permissions')
    await expect(page.getByText(locale === 'zh-TW' ? '查看所有人的通道' : '全員のトンネルを表示')).toBeVisible()
  })
}
