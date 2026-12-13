---
sidebar_position: 1
title: Meet the Qalum Desktop Interface & Themes
description: Learn how to launch Qalum Desktop, why closing the window never drops your tunnels, how to switch daylight pangolin themes and languages, and how to wake the background daemon.
---

# Meet Qalum Desktop: Interface, Themes, and Launching

**What you'll accomplish on this page**: Get comfortable launching Qalum Desktop, understand what happens when you close its window, customize the interface language and daylight pangolin themes, and see what to do if the background daemon isn't running.

Qalum Desktop is a lightweight, native cross-platform desktop app (for Windows, macOS, and Linux) that lets you handle everyday tasks without memorizing any commands.

## How to Launch Qalum Desktop

Once the `desktop` plugin is installed, you can launch it any of these ways:
- **From your operating system menu**: Search for **Qalum Desktop** in the Windows Start menu, open **Applications → Qalum Desktop** on macOS, or click its icon in your Linux application menu.
- **From your terminal**: Run `qalum desktop`. The window opens right away and returns your prompt immediately without blocking the terminal.
- **Start quietly in the system tray**: Launch with `--minimized` to start straight in the system tray without popping up a window.

:::tip If I close the window, will my tunnels disconnect?
**No!** All tunnels are kept alive by the background `qalum daemon`—Desktop is simply its control panel. You can safely close the window or even quit Qalum Desktop completely, and your running tunnels will stay connected without interruption.
:::

## Tour of the Seven Sidebar Sections

The sidebar groups Tunnels, Saved connections, Folders, and Stacks under **Workspace**, and Remote, Servers & keys, and Settings under **Manage**. The seven pages provide:

| Tab | What you'll do here |
|---|---|
| **Tunnels** | See which tunnels are currently open, copy public URLs in one click, watch live logs, open the request inspector, and stop tunnels |
| **Saved connections** | Manage your personal connection shortcuts (add, edit, rename, and connect in one click) |
| **Folders** | Manage shared local configs (`.qalum/config`) inside your team's repositories, including automatic port detection |
| **Stacks** | Add a `qalum-compose.yaml` stack file to open or close an entire multi-service stack at once |
| **Remote** | Pair this computer so you can open and close tunnels from the web console even when you're away from your desk |
| **Servers & keys** | Manage your company or staging servers, log in to approve this device, see which account is bound, and log out safely |
| **Settings** | Check your active config location, run one-click diagnostics, adjust Desktop preferences, or stop the background daemon manually |

Two handy shortcuts also sit at the bottom of the sidebar:
- **Open console ↗**: Launches your default server's web console straight in your browser.
- **Language**: Switch anytime between **繁體中文**, **English**, and **日本語** (takes effect immediately and doesn't change your CLI settings).

## Switching the Daylight Pangolin Themes

Desktop and Web use consistent navigation groups, icons, and daylight colors. Dawn brightens with cool morning light; dusk fades through warm sunset colors. Appearance stays in the top-right corner, and appearance changes do not affect tunnels.

Click **◐ Appearance** in the top-right corner of the window to customize Qalum's signature Taiwanese pangolin daylight theme:

- **Local time (default)**: Without needing location access or an internet connection, Qalum uses your computer's time zone to estimate the sun's position so the color palette and the pangolin in its burrow shift naturally throughout the day:
  - **Dawn — Returning to the burrow**: Soft morning-mist blue (light)
  - **Day — Asleep in the burrow**: Clear sky blue (light)
  - **Dusk — Waking up**: Twilight violet-gray with warm apricot (dark)
  - **Night — Out and about**: Deep starry night blue (dark)
- **Fixed time of day**: If you prefer an eye-friendly dark palette like **Dusk** or **Night** all day long, lock the theme to a single period and toggle **Scene animation** on or off.

## What If You See "The daemon is not running"?

When Qalum Desktop starts up and finds the background daemon isn't running, it first asks your operating system to launch the registered boot entry. If it still can't connect, you'll see an offline notice card.

Simply do one of the following:
1. Click **Start daemon** on the card (you'll also find this in the system tray right-click menu).
2. If autostart hasn't been registered on this computer yet, open a terminal and run `qalum daemon start`.

Desktop checks again automatically every 3 seconds—as soon as the daemon comes up, all of your servers and tunnels appear without restarting the window.

:::note Why does Desktop show a different list than one of my terminal windows?
There is only one reason this happens: that terminal has overridden the `QALUM_CONFIG_HOME` environment variable (pointing to a separate config directory). Open **Settings** in Desktop and check whether the **CLI configuration directory** shown at the top matches your terminal.
:::

:::tip Next step
Now that you know your way around the interface, see how to open tunnels, organize connections, and log in to servers day-to-day → **[Daily Workflows: Tunnels, Saved Connections, and Servers](./daily-workflows)**.
:::
