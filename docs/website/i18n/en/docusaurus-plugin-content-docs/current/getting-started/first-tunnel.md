---
sidebar_position: 3
title: Open Your First Tunnel in 5 Minutes
description: Follow three quick steps to approve your computer, launch your first public tunnel, and confirm external access works.
---

# Open Your First Tunnel in 5 Minutes

**What you'll accomplish on this page**: No complex config needed—just complete three quick actions to turn a web app or API running on your computer into a live public URL.

## Three Things to Have Ready

1. **`qalum` installed** (not installed yet? Start with [Install Qalum](./install))
2. **Your team or company's server URL and account** (we'll use `https://control.example.com` below—replace it with your own server URL)
3. **A local service running on your computer** (we'll assume `localhost:3000`; if you don't have one running right now, open another terminal and run `python3 -m http.server 3000` as a quick test page)

---

## Step 1: Log In and Approve This Computer

Run this in your terminal (`--name work` gives the server an easy-to-remember nickname—feel free to use `company` or any name you prefer):

```bash
qalum login https://control.example.com --name work
```

Your terminal prints an approval link along with a `SHA256:...` fingerprint and opens your browser automatically:

```text
To authorise this machine, open:

    https://control.example.com/console/devices/approve?handle=...

It should show the key fingerprint SHA256:9fA2...
```

On the browser page:
1. Sign in to the console with your account.
2. Glance at the fingerprint on screen to make sure it matches the one printed in your terminal.
3. Click **Approve**.

Back in your terminal, you'll see a confirmation message:

```text
Registered laptop with work as device key 3f9c…
This machine acts as morgan (Morgan Chen): every tunnel it opens is recorded under that account.
```

Congratulations! **You only need to log in once.** From now on, opening tunnels won't ask for your password, and your password is never stored on this computer—Qalum uses a dedicated device key held exclusively by this machine.

---

## Step 2: Open Your First Tunnel

Now publish port `3000` on your computer under a public name like `myapp`:

```bash
qalum connect myapp --app myapp --service-port 3000
```

Once connected, you'll see output like this:

```text
  server    work (https://control.example.com)
  app       myapp
  public    https://myapp.tunnel.example.com
  forward   → http://127.0.0.1:3000

  ⚠  the upstream is now publicly reachable; anyone with the URL can reach it

  connected · attached · Ctrl-C closes the tunnel
```

- **The `public` line is your live public URL!**
- The terminal will also ask whether you'd like to save `myapp` as a connection shortcut. Answer **`y`** to save it, and next time you only need to type `qalum connect myapp`—no need to remember `--app` or `--service-port`.
- Right now, this tunnel stays tied to your terminal window—pressing **`Ctrl-C`** closes it. To run a tunnel in the background without tying up your terminal, add **`-d`** next time (`qalum connect myapp -d`).

---

## Step 3: Verify It in a Browser!

Paste the `public` URL from above (for example, `https://myapp.tunnel.example.com`) into your browser or send it to your phone. Once your local page loads, you're officially live!

:::warning One important thing to keep in mind
**Anyone who has the public URL can reach your local service directly.**
Qalum does not automatically place a password wall in front of your service. Remember to press `Ctrl-C` (or run `qalum disconnect myapp`) when you finish testing, and if your service exposes sensitive data, protect it with authentication in your own app.
:::

---

## Stuck? Three Common First-Time Hiccups

- **"Name already taken" or unable to use `myapp`**: A teammate may already be using `myapp`. Try another name (such as `--app morgan-app`) and run the command again.
- **Opening the public URL returns `503`**: Your tunnel itself is working, but the local app on `localhost:3000` isn't running yet (or crashed). Start your local service and refresh the page—it will come right back without reopening the tunnel.
- **Can't reach the server at all**: Run `qalum doctor`. Like a quick health check, it inspects your network, keys, and local ports one by one and tells you exactly what needs attention.

:::tip Where would you like to go next?
- Prefer a visual, one-click interface? Head over to the **[Qalum Desktop Guide](../desktop/getting-started)**
- Want more practical terminal tips (background mode, debugging webhooks, sharing config with your team)? Read **[Opening, Viewing, and Closing Tunnels](../cli/tunnels)**
:::
