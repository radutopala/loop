---
title: Code Signing Policy
---
How Loop's release files are signed, who can approve a signature, and what data Loop sends where.

> **Status:** the Windows part of this policy isn't in effect yet. Windows builds are currently unsigned.

**Related docs:** [Desktop App](desktop-app.md) | [Security Model](security.md) | [Daemon](daemon.md)

---

## Signatures

| Files | Signed by |
|---|---|
| macOS app (`.dmg`, `.zip`) | A Developer ID Application certificate, notarized by Apple |
| Windows installer (`.exe`) and the Loop programs inside it | Free code signing provided by [SignPath.io](https://signpath.io), certificate by [SignPath Foundation](https://signpath.org) |

Once signing is in effect, Windows shows **SignPath Foundation** as the publisher.

Every release asset, signed or not, also has a build provenance attestation. Check a download with:

```sh
gh attestation verify <file> --repo radutopala/loop
```

## What gets signed

- Only files built from the source in [radutopala/loop](https://github.com/radutopala/loop), by its [release workflow](https://github.com/radutopala/loop/blob/main/.github/workflows/release.yaml) on GitHub Actions, from a release tag. Files built on anyone's own computer are never submitted.
- Third-party open-source programs and libraries shipped with Loop, such as Electron and whisper.cpp, aren't signed as Loop's own. The signed installer may include them.

## Team roles

| Role | Members |
|---|---|
| Authors (commit to the repository) | [radutopala](https://github.com/radutopala) |
| Reviewers (review changes from everyone else) | [radutopala](https://github.com/radutopala) |
| Approvers (approve each signing request) | [radutopala](https://github.com/radutopala) |

Every member uses multi-factor authentication on GitHub and SignPath. Each release's signing request is approved by hand.

## Privacy policy

Loop runs on your computer. It has no analytics or usage reporting, and its data is kept on your machine: in `~/.loop`, in your projects' `.loop` directories, and in a `loop` folder in your user config directory (the API token and the project configs you've trusted).

**Loop makes these connections on its own:**

| Connects to | When | Why |
|---|---|---|
| GitHub | At app start, then every 30 minutes | Checks for a new Loop version. It's downloaded only when you choose to. |
| Anthropic's download server (`storage.googleapis.com`) | While the daemon runs, every 30 minutes, and on image builds | Checks for a new Claude Code version |
| Container registries and package servers | When an image is pulled or built | Gets the images agents run in |

These requests don't include your messages or files. As with any connection, the server sees your IP address.

**Loop sends your content only to services you use through it:**

| Service | What it gets |
|---|---|
| Anthropic, or the API address you configure | What your agents work with: messages, and the files and command output they read. Claude Code runs the agents and makes its own connections; see [its data usage page](https://code.claude.com/docs/en/data-usage) and [Anthropic's privacy policy](https://www.anthropic.com/legal/privacy). |
| Discord or Slack | Messages in the channels you connect, if you set up either one ([Discord](https://discord.com/privacy), [Slack](https://slack.com/trust/privacy/privacy-policy)) |
| GitHub or GitLab | Your commits, pull requests and review comments, when you or an agent push or post them, plus status checks of the pull requests Loop watches ([GitHub](https://docs.github.com/en/site-policy/privacy-policies/github-general-privacy-statement), [GitLab](https://about.gitlab.com/privacy/)) |
| Cloudflare | Traffic to a playground you share publicly. Sharing is off by default ([Cloudflare](https://www.cloudflare.com/privacypolicy/)). |
| Hugging Face | Only the request to download the speech model, if you turn on dictation. Audio is transcribed on your computer ([Hugging Face](https://huggingface.co/privacy)). |

Agents, plugins, and the sites you open in Loop's browser can make other connections, depending on what you ask them to do and what you install. The [Security Gate](gates.md) controls what agents may reach.

## Uninstalling

1. Stop and remove the background service: `loop daemon:stop`. On Windows, run it as administrator.
2. Uninstall the app: on Windows, from **Settings → Apps**; on macOS, move **Loop** to the Trash; on Linux, delete the AppImage or remove the `.deb` package.
3. To delete Loop's data too, delete `~/.loop` and the `loop` folder in your user config directory (`~/Library/Application Support` on macOS, `~/.config` on Linux, `%AppData%` on Windows). This removes your channels, messages and settings, and can't be undone.
4. Loop's Docker containers, images and volumes stay until you remove them in Docker. Loop's own container names start with `loop-`.

## Reporting a problem

If a signed file looks wrong, [open an issue](https://github.com/radutopala/loop/issues). To report misuse of a SignPath Foundation certificate, write to support@signpath.io.
