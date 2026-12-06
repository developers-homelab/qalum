import type {SidebarsConfig} from '@docusaurus/plugin-content-docs';

const sidebars: SidebarsConfig = {
  manualSidebar: [
    {
      type: 'category',
      label: '新手入門',
      collapsible: true,
      collapsed: false,
      items: [
        'getting-started/what-is-qalum',
        'getting-started/install',
        'getting-started/first-tunnel',
      ],
    },
    {
      type: 'category',
      label: '桌面版操作指南（Desktop）',
      collapsible: true,
      collapsed: false,
      items: [
        'desktop/getting-started',
        'desktop/daily-workflows',
        'desktop/folders-stacks-remote',
      ],
    },
    {
      type: 'category',
      label: 'CLI 指令操作指南',
      collapsible: true,
      collapsed: false,
      items: [
        'cli/login-and-servers',
        'cli/tunnels',
        'cli/team-local-config',
        'cli/inspect-and-replay',
        'cli/remote-control',
        'cli/daemon-and-autostart',
        'cli/ci-and-automation',
        'cli/reference',
      ],
    },
    {
      type: 'category',
      label: '多服務連線組（Compose）',
      collapsible: true,
      collapsed: false,
      items: [
        'compose/guide',
        'compose/commands',
      ],
    },
    {
      type: 'category',
      label: '架設與維運伺服器（Server）',
      collapsible: true,
      collapsed: true,
      items: [
        'server/planning',
        'server/deploy-docker',
        'server/reverse-proxy',
        'server/users-and-sso',
        'server/configuration',
        'server/maintenance',
      ],
    },
    {
      type: 'category',
      label: '開發者專區：API 與 Plugin',
      collapsible: true,
      collapsed: true,
      items: [
        'developers/daemon-api-protocol',
        'developers/daemon-api-endpoints',
        'developers/plugin-specification',
        'developers/build-a-plugin',
        'developers/source-and-design',
      ],
    },
  ],
};

export default sidebars;
