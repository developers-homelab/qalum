---
sidebar_position: 1
title: What Is Qalum?
description: A plain-English guide to what Qalum is, the everyday development headaches it solves, and which tool to start with.
---

# What Is Qalum, and How Can It Help You?

When building a web app or API, you have almost certainly run into moments like these:
- Your new UI is running on `localhost:3000` and you want a client or remote teammate to preview it—without deploying to production just for a quick look.
- You are integrating **webhooks** from LINE, Stripe, or GitHub, and their server requires a public HTTPS URL while your code is still running under a local debugger.
- You want to test a local web page on a real phone, but your phone cannot reach a computer behind your company's internal network.

**Qalum** (the Bunun word for the Taiwanese pangolin) is an open-source tool built to solve these exact headaches. It turns a service running on your computer into a secure, public HTTPS URL—**without changing corporate firewall rules, requesting a static IP, or configuring router port forwarding**.

## How It Works in One Diagram

Why don't you need to open any firewall ports? The key is **connecting from the inside out**:

```mermaid
flowchart LR
  Guest["Teammate / Phone / Webhook<br/>visits https://demo.tunnel.example.com"]
  Server["Your team's Qalum Server"]
  LocalQalum["Qalum on your computer"]
  App["Your local service<br/>localhost:3000"]

  Guest -->|"1. External request arrives"| Server
  LocalQalum -.->|"Opens a secure outbound tunnel ahead of time"| Server
  Server -->|"2. Forwards back through the tunnel"| LocalQalum
  LocalQalum -->|"3. Delivers to your local service"| App
```

1. Qalum on your computer reaches **outbound** to the server and holds open a persistent connection (called a **tunnel**).
2. When someone visits the public URL assigned to you, the server routes that request back to your computer through the existing tunnel.
3. Local Qalum hands the request to your local service (such as `localhost:3000`) and sends the response right back.

Because your computer initiates the connection outbound—just like browsing the web—you never have to open an inbound port on your office or home firewall.

## Which Tool Should I Use? Pick Your Starting Point in 30 Seconds

Qalum gives you three ways to work, and they all share the same local background engine—so **a tunnel you open in Desktop shows up in your terminal, and vice versa**. Simply start with whichever feels most comfortable:

| How you prefer to work | Recommended tool | Best suited for |
|---|---|---|
| **Prefer clicking over memorizing commands** | **Qalum Desktop** | Opening and closing tunnels day-to-day, viewing live status and logs, and managing folders and stacks in a window → [Go to the Desktop guide](../desktop/getting-started) |
| **Comfortable in the terminal, testing webhooks, or running CI** | **Qalum CLI (`qalum` command)** | Opening a tunnel in one line, capturing and replaying webhooks from the terminal, or automating workflows in scripts → [Go to the CLI guide](../cli/tunnels) |
| **Running multiple frontend and backend services together** | **Qalum Compose (stacks)** | Writing a single `qalum-compose.yaml` stack file so your whole team can bring up every service's tunnel in dependency order with one action → [Go to the Compose guide](../compose/guide) |
| **Hosting and operating a server for your team** | **Qalum Server** | Deploying your own Qalum Server and web console using the official Docker image → [Go to the Server guide](../server/planning) |

## Four Everyday Terms to Know First

You will see these four terms throughout the manual. Take 20 seconds to learn the difference now, and the rest of the guide will feel effortless:

- **Server**: The Qalum host your team or company runs to issue public URLs and manage accounts (usually reached at a management address like `https://control.example.com`).
- **Connection**: A saved "bookmark" or shortcut on your computer that remembers which local port to forward and which URL prefix you prefer, so you don't have to retype flags next time.
- **Tunnel**: A connection that is actively open and carrying live traffic. Closing a tunnel does not delete your saved connection.
- **Console**: The web interface you open in a browser at your server's address to sign in, approve new computers, and—if you are an admin—manage team members.

:::tip Next step
Ready to try it? Let's spend two minutes installing Qalum on your computer → **[Install Qalum](./install)**.
:::
