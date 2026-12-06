import {themes as prismThemes} from 'prism-react-renderer';
import type {Config} from '@docusaurus/types';
import type * as Preset from '@docusaurus/preset-classic';

const baseUrl = process.env.DOCUSAURUS_BASE_URL || '/qalum/';

const config: Config = {
  title: 'Qalum',
  tagline: '把本機服務安全公開到網際網路的操作手冊',
  favicon: 'img/favicon.svg',

  url: 'https://developers-homelab.github.io',
  baseUrl,

  organizationName: 'developers-homelab',
  projectName: 'qalum',

  onBrokenLinks: 'throw',

  i18n: {
    defaultLocale: 'zh-Hant',
    locales: ['zh-Hant', 'en', 'ja'],
    localeConfigs: {
      'zh-Hant': {
        label: '正體中文',
        direction: 'ltr',
        htmlLang: 'zh-TW',
      },
      en: {
        label: 'English',
        direction: 'ltr',
        htmlLang: 'en',
      },
      ja: {
        label: '日本語',
        direction: 'ltr',
        htmlLang: 'ja',
      },
    },
  },

  markdown: {
    mermaid: true,
    hooks: {
      onBrokenMarkdownLinks: 'throw',
    },
  },

  themes: ['@docusaurus/theme-mermaid'],

  scripts: [
    {
      src: `${baseUrl}js/daylight-init.js`,
      async: false,
    },
  ],

  presets: [
    [
      'classic',
      {
        docs: {
          sidebarPath: './sidebars.ts',
          routeBasePath: 'docs',
          editUrl: 'https://github.com/developers-homelab/qalum/tree/main/docs/website/',
          showLastUpdateTime: false,
        },
        blog: false,
        theme: {
          customCss: './src/css/custom.css',
        },
      } satisfies Preset.Options,
    ],
  ],

  themeConfig: {
    image: 'img/burrow/day-backdrop.webp',
    colorMode: {
      defaultMode: 'light',
      disableSwitch: false,
      respectPrefersColorScheme: false,
    },
    navbar: {
      title: 'Qalum',
      logo: {
        alt: 'Qalum Logo',
        src: 'img/logo/qalum-mark.webp',
      },
      items: [
        {
          type: 'docSidebar',
          sidebarId: 'manualSidebar',
          position: 'left',
          label: '新手入門',
        },
        {
          to: '/docs/desktop/getting-started',
          label: '桌面版',
          position: 'left',
        },
        {
          to: '/docs/cli/login-and-servers',
          label: 'CLI 指令',
          position: 'left',
        },
        {
          to: '/docs/compose/guide',
          label: 'Compose',
          position: 'left',
        },
        {
          to: '/docs/server/planning',
          label: '架設 Server',
          position: 'left',
        },
        {
          to: '/docs/developers/daemon-api-protocol',
          label: 'API 與 Plugin',
          position: 'left',
        },
        {
          type: 'localeDropdown',
          position: 'right',
        },
        {
          href: 'https://github.com/developers-homelab/qalum',
          label: 'GitHub',
          position: 'right',
        },
      ],
    },
    footer: {
      style: 'light',
      links: [
        {
          title: '開始使用',
          items: [
            {
              label: '認識 Qalum',
              to: '/docs/getting-started/what-is-qalum',
            },
            {
              label: '安裝 Qalum',
              to: '/docs/getting-started/install',
            },
            {
              label: '5 分鐘開第一條通道',
              to: '/docs/getting-started/first-tunnel',
            },
            {
              label: '桌面版操作指南',
              to: '/docs/desktop/getting-started',
            },
          ],
        },
        {
          title: '日常與維運',
          items: [
            {
              label: 'CLI 指令操作指南',
              to: '/docs/cli/tunnels',
            },
            {
              label: '多服務連線組（Compose）',
              to: '/docs/compose/guide',
            },
            {
              label: '用 GitHub 映像架設 Server',
              to: '/docs/server/deploy-docker',
            },
            {
              label: '疑難排解與備份',
              to: '/docs/server/maintenance',
            },
          ],
        },
        {
          title: '開發者與設計',
          items: [
            {
              label: 'Daemon API 協定',
              to: '/docs/developers/daemon-api-protocol',
            },
            {
              label: 'CLI Plugin 規範',
              to: '/docs/developers/plugin-specification',
            },
            {
              label: '四時配色與名詞表',
              to: '/docs/developers/source-and-design',
            },
            {
              label: 'GitHub Repository',
              href: 'https://github.com/developers-homelab/qalum',
            },
          ],
        },
      ],
      copyright: `Copyright © ${new Date().getFullYear()} Qalum Contributors · Apache License 2.0 · Built with Docusaurus.`,
    },
    prism: {
      theme: prismThemes.github,
      darkTheme: prismThemes.dracula,
      additionalLanguages: [
        'bash',
        'powershell',
        'yaml',
        'json',
        'nginx',
        'go',
        'csharp',
        'docker',
        'http',
        'toml',
        'ini',
      ],
    },
    mermaid: {
      theme: {light: 'neutral', dark: 'dark'},
    },
  } satisfies Preset.ThemeConfig,
};

export default config;
