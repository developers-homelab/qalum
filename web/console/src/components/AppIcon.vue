<script setup lang="ts">
withDefaults(defineProps<{ name: string; size?: number }>(), { size: 20 })
const paths: Record<string, string> = {
  tunnels: 'M10 13a5 5 0 0 0 7 0l3-3a5 5 0 0 0-7-7l-2 2M14 11a5 5 0 0 0-7 0l-3 3a5 5 0 0 0 7 7l2-2',
  key: 'M14 14a6 6 0 1 0-4-4L3 17v4h4v-3h3v-3Z',
  device: 'M4 3h16v13H4ZM1 20h22M9 16v4m6-4v4',
  overview: 'M3 3h7v7H3ZM14 3h7v7h-7ZM3 14h7v7H3ZM14 14h7v7h-7Z',
  history: 'M3 11a9 9 0 1 1 2 7M3 4v7h7M12 7v5l3 2',
  users: 'M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2M16 3a4 4 0 0 1 0 8M22 21v-2a4 4 0 0 0-3-4M9 3a4 4 0 1 0 0 8 4 4 0 0 0 0-8',
  pending: 'M9 3H4v18h16V3h-5M9 2h6v4H9ZM8 13l3 3 5-6',
  roles: 'M12 2 3 6v6c0 6 9 10 9 10s9-4 9-10V6ZM8 12l3 3 5-6',
  menu: 'M4 6h16M4 12h16M4 18h16',
  close: 'm6 6 12 12M18 6 6 18',
  refresh: 'M20 4v6h-6M4 20v-6h6M4 9a8 8 0 0 1 13-5l3 6M4 14l3 6a8 8 0 0 0 13-5',
  arrow: 'M4 12h16m-6-6 6 6-6 6',
  logout: 'M9 4H3v16h6M12 12h9m-4-4 4 4-4 4',
  chevron: 'm9 5 7 7-7 7',
  copy: 'M9 9h11v11H9ZM5 15H4V4h11v1',
  check: 'm5 12 5 5 9-10',
  account: 'M12 3a4 4 0 1 0 0 8 4 4 0 0 0 0-8M4 21v-1a6 6 0 0 1 6-6h4a6 6 0 0 1 6 6v1',
  audit: 'M5 3h10l4 4v14H5ZM15 3v4h4M8 11h8M8 15h8M8 19h5',
  remote: 'M3 12h18v8H3ZM7 16h4M15 16h2M8 8a5.5 5.5 0 0 1 8 0M5.5 5a9 9 0 0 1 13 0',
  search: 'M11 4a7 7 0 1 0 0 14 7 7 0 0 0 0-14M20 20l-4-4',
  lock: 'M6 11h12v10H6ZM8 11V7a4 4 0 0 1 8 0v4',
  info: 'M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18M12 11v6M12 7.5v.5',
  external: 'M14 4h6v6M20 4l-9 9M18 14v6H4V6h6',
  folder: 'M3 6h6l2 2h10v11H3Z',
  minus: 'M5 12h14',
  plus: 'M12 5v14M5 12h14',
  gear: 'M12 9a3 3 0 1 0 0 6 3 3 0 0 0 0-6M12 2v3M12 19v3M2 12h3M19 12h3M4.9 4.9 7 7M17 17l2.1 2.1M4.9 19.1 7 17M17 7l2.1-2.1',
}
</script>
<template>
  <svg :width="size" :height="size" viewBox="0 0 24 24" fill="none" stroke="currentColor"
    stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" class="app-icon">
    <path :d="paths[name] || paths.overview" />
  </svg>
</template>
<style scoped>.app-icon { flex: none; vertical-align: middle; }</style>

