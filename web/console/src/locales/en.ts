// en.ts is the reference table: every other locale is checked against its keys
// by locales.test-ish discipline (a missing key falls back here rather than
// rendering the key name at the user).
import { appearanceEn } from './appearance'
import { en as uxEn } from './ux'
import { designEn } from './design'
import { oidcEn } from './oidcProviders'
import { accountEn } from './account'
import { auditEn } from './audit'
import { remoteEn } from './remote'
import { rolesEn } from './roles'
import { settingsEn } from './settings'

const messages = {
  ...appearanceEn, ...uxEn, ...designEn, ...oidcEn, ...accountEn, ...auditEn, ...remoteEn, ...rolesEn, ...settingsEn,
  appTitle: 'QALUM console',

  // login
  signIn: 'Sign in',
  username: 'Username',
  password: 'Password',
  signingIn: 'Signing in…',
  signOut: 'Sign out',
  loginFailed: 'That username and password combination was not accepted.',
  loginThrottled: 'Too many attempts. Wait a moment and try again.',
  loginUnavailable: 'Password sign-in is disabled on this deployment.',
  loginTryLater: 'The server cannot check sign-ins right now. Try again in a moment.',
  signInWith: 'Sign in with {provider}',
  orContinueWith: 'or',
  noLoginMethod: 'No sign-in method is configured on this deployment.',

  // navigation
  navMine: 'My tunnels',
  navUsers: 'Users',
  navConnections: 'Connections',
  navSessions: 'History',

  // connections
  connections: 'Connections',
  liveOnNode: 'Live on node {node}',
  noConnections: 'No tunnels are open on this node.',
  colOwner: 'Owner',
  colDevice: 'Device',
  colAddress: 'Address',
  colPublicHost: 'Public host',
  colUptime: 'Up',
  colRequests: 'Requests',
  colTraffic: 'Traffic',
  colActions: '',
  close: 'Close',
  closing: 'Closing…',
  closeConfirm: 'Close {host}? The tunnel stops serving and the client will not reconnect.',
  closed: 'Closed {host}. The name is free again immediately.',
  nodeScope: 'This view covers this node only.',
  trustedAddress: 'from a trusted proxy',
  opensInNewTab: ' (opens in a new tab)',
  copyUrl: 'Copy URL',
  copyTunnelUrl: 'Copy the URL of {host}',
  copyTunnelUrlFailed: 'Copy was unavailable. Copy the link from its right-click menu instead.',

  // devices
  devices: 'Device logins',
  colState: 'State',
  stateConnected: 'connected',
  stateIdle: 'idle',
  stateRevoked: 'revoked',
  revoke: 'Revoke',
  revoking: 'Revoking…',
  revoked: 'Revoked {label}.',
  never: 'never',

  // users
  users: 'Users',
  newUser: 'New user',
  create: 'Create',
  creating: 'Creating…',
  cancel: 'Cancel',
  displayName: 'Display name',
  makeAdmin: 'Administrator',
  colUser: 'User',
  colStatus: 'Status',
  statusActive: 'active',
  statusSuspended: 'suspended',
  loadMore: 'Load more',
  suspend: 'Suspend',
  resume: 'Resume',
  promote: 'Make admin',
  demote: 'Remove admin',
  deleteUser: 'Delete',
  suspendConfirm: 'Suspend {name}? Their tunnels close now and they cannot sign in until resumed.',
  deleteConfirm: 'Delete {name}? Their session history and audit records are kept.',
  deleteCascadeConfirm:
    '{name} holds {count} live tunnel(s). Deleting closes them. Continue?',
  suspended: 'Suspended {name}; {count} tunnel(s) closed.',
  resumed: 'Resumed {name}.',
  deleted: 'Deleted {name}.',
  userCreated: 'Created {name}.',
  liveTunnels: 'Live tunnels',
  sessionCount: 'Sessions',
  deviceCount: 'Devices',
  apiKeyCount: 'API keys',
  revokedCount: 'revoked',

  // sessions
  sessionHistory: 'Session history',
  noSessions: 'No sessions recorded.',
  colStarted: 'Started',
  colEnded: 'Ended',
  colReason: 'Reason',
  colPrefix: 'Prefix',
  stillOpen: 'open',
  onlyOpen: 'Open only',

  // shared
  refresh: 'Refresh',
  loading: 'Loading…',
  retry: 'Retry',
  dismiss: 'Dismiss',
  errorGeneric: 'Something went wrong.',
  errorForbidden: 'You do not have permission to do that.',
  errorConflict: 'That is not allowed right now.',
  sessionExpired: 'Your session ended. Sign in again.',
  language: 'Language',

  // navigation for the 2026-09-06 authentication screens
  navDevices: 'Devices',
  navPending: 'Approvals',
  navRoles: 'Roles and permissions',

  // device-key approval (AUTH-023)
  deviceApprovalTitle: 'Authorise a machine',
  deviceApprovalIntro:
    'A machine running qalum login is waiting for you. Approve it only if you started that login yourself, and check the fingerprint matches the one it printed.',
  deviceApprovalEmpty: 'Nothing is waiting for approval.',
  deviceApprovalNoLink: 'Open the link qalum login printed on your machine to approve it here.',
  deviceApprovalGone: 'Nothing is waiting under this link: it has expired or was already answered. Run qalum login again.',
  deviceUnnamed: 'unnamed machine',
  deviceExpires: 'expires {at}',
  deviceApproved: 'Approved as device key {id}.',
  deviceRejected: 'Rejected.',
  deviceManualTitle: 'Paste a public key instead',
  deviceManualIntro:
    'For a machine that can neither open a browser nor copy a URL out of one. Run qalum login there and paste the key it prints.',
  devicePublicKey: 'Public key',
  deviceHostname: 'Hostname',
  deviceRegister: 'Register',
  approve: 'Approve',
  reject: 'Reject',

  // what the approval page says about a login (AUTH-025..AUTH-027)
  deviceApprovalAccount: 'Approving binds this machine to {name}. Every tunnel it opens will be recorded under this account.',
  deviceApprovalSwitchAccount: 'Not the right account? Sign out',
  deviceApprovalNotPermitted:
    'This account may not add device keys: it does not hold the devicekeys:create permission. Ask an administrator for it, or sign in with another account. You can still reject this login.',
  deviceApprovalOrigin: 'This login was started from {addr}, {at}.',
  deviceApprovalOriginMismatch:
    'This login came from {addr}, not from the network you are on ({viewer}). Unless you are logging in to another machine yourself, over SSH for example, reject it.',
  deviceApprovalWillAskCode:
    'Your account asks for a confirmation code: approving shows a code to type into the terminal where qalum login is running.',
  deviceApprovalCodeTitle: 'Type this code into the terminal',
  deviceApprovalCodeIntro:
    'qalum login is waiting for it on the machine you approved. qalum never asks you for this code anywhere else: do not read it out or send it to anyone.',
  deviceApprovalCodeOnce: 'It is shown only this once.',
  deviceApprovalAwaiting:
    'You approved this login. It finishes when the code you were shown is typed into its terminal. The code is not shown again: if you did not keep it, cancel and run qalum login again.',
  deviceApprovalCancel: 'Cancel this login',
  deviceApprovalCancelled: 'Login cancelled.',
  deviceApprovalEnded: 'This login has ended without a key: the code ran out, the login expired, or it was cancelled.',
  deviceApprovedNotYou: 'Did not start this login yourself? Revoke the key now; any tunnel it opened closes with it.',
  deviceApprovedRevoke: 'Revoke this key',
  deviceApprovedRevoked: 'Revoked device key {id}.',
  deviceLoginConfirmTitle: 'Confirmation code for new devices',
  deviceLoginConfirmHelp:
    'After you approve, the page shows a code that has to be typed into the terminal running qalum login. A login you were tricked into approving cannot finish without it. API keys are not affected.',
  registeredFrom: 'Registered from',
  addedAt: 'Added',

  // linking an OIDC sign-in (AUTH-050)
  linkTitle: 'This sign-in is not recognised',
  linkIntro: 'You signed in as {subject} at {issuer}, which is not yet linked to an account here.',
  linkBindTitle: 'I already have an account',
  linkBindIntro: 'Sign in with its password once, and this provider will work from now on.',
  linkBindAction: 'Link to this account',
  linkCreateTitle: 'Create a new account',
  linkCreateIntro: 'Make an account for this sign-in.',
  linkCreateDisabled: 'This deployment does not create accounts for new sign-ins. Ask an administrator.',
  linkCreateAction: 'Create an account',
  linkPendingApproval: 'Your account was created and is waiting for an administrator to approve it.',

  // the account approval queue (AUTH-054)
  pendingUsersTitle: 'Accounts awaiting approval',
  pendingUsersIntro: 'A first sign-in through an identity provider makes an account that can do nothing until approved.',
  pendingUsersEmpty: 'Nothing is waiting for approval.',
  userApproved: 'Approved {name}.',
  userRejected: 'Rejected {name}. They can ask again.',
  signInIdentity: 'Sign-in',
  signInUnknown: 'no sign-in recorded',
  requested: 'Requested',
  name: 'Name',

  // roles (AUTH-070)
  rolesTitle: 'Roles and permissions',
  roleBuiltin: 'built in',
  roleGranted: 'Assigned {role} to {name}.',
  roleRevoked: 'Removed {role} from {name}.',
  linkNoneTitle: 'No sign-in is waiting',
  linkNoneIntro: 'This page finishes a sign-in from an identity provider. There is none in progress — start one from the login page.',
  linkNoneAction: 'Back to your tunnels',
  myDeviceKeys: 'Device keys',
  myDeviceKeysIntro: 'Machines you have authorised with qalum login. Revoking one closes its tunnels immediately.',
  myDeviceKeysNone: 'No machine has been authorised yet. Run qalum login on one.',
  myApiKeys: 'API keys',
  myApiKeysIntro: 'For CI and anything without a person at the keyboard. Supply it as QALUM_HOST plus QALUM_TOKEN.',
  myApiKeysNone: 'No API keys.',
  userDeviceKeysNone: 'This user has no device keys.',
  userApiKeysNone: 'This user has no API keys.',
  apiKeyNew: 'New API key',
  apiKeyLabel: 'Label',
  apiKeyCreate: 'Create',
  apiKeyShownOnce: 'Copy this now — it is not shown again.',
  apiKeyCreated: 'Created {label}.',
  myIdentities: 'Linked sign-ins',
  myIdentitiesIntro: 'Identity-provider accounts that can sign in as you.',
  myIdentitiesNone: 'No linked sign-ins.',
  unlink: 'Unlink',
  identityUnlinked: 'Unlinked {subject}.',
  fingerprint: 'Fingerprint',
  lastUsed: 'Last used',
  confirmRevokeKey: 'Revoke {label}? Its tunnels stop and it cannot connect again.',
  navCredentials: 'My credentials',
  errorUnreachable: 'The server could not be reached. This page cannot say what is there until it can ask.',
  // the qalum redesign
  skipToContent: 'Skip to content',
  menu: 'Menu',
  navPrimary: 'Console sections',
  navGroupYours: 'Yours',
  navGroupDeployment: 'Deployment',
  navOverview: 'Overview',
  confirm: 'Confirm',
  colActionsLabel: 'Actions',
  openCount: '{count} open',
  updatedAt: 'updated {time}',
  overviewLive: 'Tunnels open now',
  overviewAccounts: 'Accounts awaiting approval',
  overviewUnavailable: 'This could not be read.',
}

export default messages as { [K in keyof typeof messages]: string }
