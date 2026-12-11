<!-- readme-kind: tool -->
# mwb

[![CI](https://github.com/bketelsen/mwb/actions/workflows/ci.yml/badge.svg)](https://github.com/bketelsen/mwb/actions/workflows/ci.yml)

mwb is a Linux and macOS client for people who use [Microsoft PowerToys Mouse Without Borders](https://learn.microsoft.com/en-us/windows/powertoys/mouse-without-borders) on Windows. Share the Windows machine's keyboard and mouse with your Linux or macOS machine over the network.

**Status:** pre-release. Linux needs uinput access, and macOS needs Accessibility permission.

**Documentation:** [bketelsen.github.io/mwb](https://bketelsen.github.io/mwb/)

## What it does

- **Receive keyboard and mouse input.** Control Linux or macOS from the Windows machine. [How it works](https://bketelsen.github.io/mwb/concepts/how-it-works/)
- **Run at login.** Use a systemd user service on Linux or a LaunchAgent on macOS. [Run mwb](https://bketelsen.github.io/mwb/guides/run/)

## Install

```sh
brew tap bketelsen/tap
brew install --cask bketelsen/tap/mwb
```

The Homebrew cask is experimental. The [install guide](https://bketelsen.github.io/mwb/getting-started/install/) covers the deb and rpm release packages, source builds, updates, and platform requirements.

## Use

First, complete [Linux setup](https://bketelsen.github.io/mwb/getting-started/linux/) or [macOS setup](https://bketelsen.github.io/mwb/getting-started/macos/). Create `~/.config/mwb/config.toml` with your Windows host and PowerToys security key as the [configuration guide](https://bketelsen.github.io/mwb/guides/configuration/) shows. Then run:

```sh
mwb
```

In PowerToys Mouse Without Borders, select **Refresh connections** and place the client in the device layout. [Run mwb](https://bketelsen.github.io/mwb/guides/run/) explains services, flags, and logs.

## Fork additions

This fork adds features for sharing a Windows PC with a Mac when the Windows PC runs the standalone Microsoft Garage Mouse Without Borders 2.1.x and blocks inbound connections. Control is one way: the Windows PC drives the Mac, and the Mac never sends input to the Windows PC.

- **Listen mode.** With `listen = true`, mwb waits for the Windows PC to connect instead of dialing out. Only connections from `host` are accepted.
- **Garage MWB.** Detects and speaks the key scheme used by Garage MWB 2.1.x, as well as PowerToys.
- **Clipboard.** Copied text goes both ways. Set `clipboard = false` to turn it off.
- **Files.** Copy a file on Windows, move to the Mac and paste. It is saved to `~/Downloads/MWB` and placed on the clipboard. Windows MWB only sends the first file of a multi-file copy and refuses folders and files over 100 MB, so zip several files first.
- **Stuck keys and clicks.** Keys and buttons held when the cursor leaves the Mac are released, and every injected event carries the modifier state the Windows PC sent.
- **Menu bar app.** MWB Status shows whether the Windows PC is connected and the last file received. It can open the received files folder and the log, and start, restart or stop mwb.

### Set up on macOS

Create `~/.config/mwb/config.toml`:

```toml
host = "192.168.1.50"       # the Windows PC
key = 'YourSecurityKey'     # the security key shown in Mouse Without Borders
name = "mac"
listen = true
```

Then build, install and start everything at login:

```sh
MWB_CODESIGN_IDENTITY="my-codesign-cert" macos/install.sh
```

`MWB_CODESIGN_IDENTITY` is optional. Without a stable identity, macOS asks for Accessibility again after every rebuild. A self-signed code signing certificate made in Keychain Access works. Grant Accessibility to `~/.local/bin/mwb` in System Settings > Privacy & Security.

On the Windows PC, add the Mac's name and IP address in Mouse Without Borders and click **Apply**. Windows MWB only retries a dropped connection once, so after the Mac sleeps or changes network, click **Apply** or use the reconnect hotkey (Ctrl+Alt+R by default).

`macos/uninstall.sh` removes everything except your config and received files.

## Develop

```sh
mise install   # the pinned tools
make ci        # the local CI gate
```

[Build from source](https://bketelsen.github.io/mwb/contributing/build/) explains the build, checks, and site targets.

## Where to go next

- [AGENTS.md](AGENTS.md): the rules for agents and contributors.
- [docs/README.md](docs/README.md): the decisions, designs, specs, and plans.
- [SECURITY.md](SECURITY.md): report a vulnerability privately.
- [LICENSE](LICENSE): MIT.
