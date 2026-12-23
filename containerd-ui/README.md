# Containerd UI

Containerd UI is a Windows desktop application for managing containerd environments and projects through a graphical interface. It uses a bundled Alpine Linux distribution in WSL2 with containerd, nerdctl, and BuildKit, so you do not need to install those runtime tools separately.

> **Status: Stable.** The application is intended for regular use with the supported Windows and WSL2 runtime described below.

## Supported Environment

- 64-bit Windows 10/11 with WSL2 enabled;
- the bundled `Alpine-ContainerdUI` WSL2 distribution;
- OpenRC, containerd, nerdctl, and BuildKit in the bundled distribution.

The offline setup installer imports the prepared runtime distribution. The application uses the containerd gRPC API as its primary access path and falls back to WSL commands with nerdctl when needed.

## Features

- **Status** — inspect WSL, containerd, nerdctl, BuildKit, and deployment-tool status; install or configure components and start or stop BuildKit.
- **Containers** — inspect and manage containers, run bulk operations, and follow long-running operations with progress and cancellation.
- **Images and volumes** — inspect, update, and remove images; review and remove unused volumes.
- **Networks** — inspect network drivers and connected containers, create user-defined networks, and remove custom networks. The connected-container list supports search and pagination.
- **Resources** — monitor system RAM, CPU, and disk usage, view recent usage history, and inspect per-container CPU, memory, network I/O, and process counts.
- **Logs** — select a container, search and filter logs, follow new output live, copy or export results, and clear a container's logs.
- **Clean** — clean temporary and nerdctl cache data, BuildKit cache, unused volumes and networks, and untagged images; run a full cleanup.
- **Deployment** — deploy behind Traefik with Let's Encrypt or through Cloudflare Tunnel; check DNS, ports, and required tools; inspect proxy logs and roll back a deployment.
- **Settings** — configure the runtime and build options, select the interface language, and manage multiple projects.

The **Compress VHDX** operation in Clean requests administrator approval, closes the application, stops all WSL distributions, and then compacts the selected distribution's virtual disk. Running containers and WSL terminals are interrupted; reopen the application after the helper reports the result.

## Quick Start

1. Enable WSL2, then run `dist\Alpine-ContainerdUI-Setup.exe` to install the bundled runtime.
2. Launch `dist\containerd-ui.exe`.
3. In **Settings**, select the project folder containing `compose.yaml` or `docker-compose.yml`.
4. Check **Status**, then use **Containers** to build or start the project.
5. Configure deployment in **Deploy** if you want to publish the project behind a domain.

If you are building the application from source, start the bundled distro and run the build script from this repository's `containerd-ui` directory:

```powershell
wsl -d Alpine-ContainerdUI
```

```sh
cd /mnt/<drive>/<path-to-repository>/containerd-ui
sh build.sh
```

The script cross-compiles the Windows application to `dist\containerd-ui.exe`. To build the offline WSL runtime installer from PowerShell in this directory, run:

```powershell
.\build-offline-installer.ps1
```

The installer build requires internet access, WSL2, and Go on Windows. The generated setup executable is `dist\Alpine-ContainerdUI-Setup.exe`.

## Configuration

Application settings are stored in `config.json` next to the executable. Settings include the WSL runtime, active project and project list, build behavior, deployment options, and interface language. See the [configuration guide](docs/configuration.md) before editing the file manually.

## Documentation

- [Full documentation index](docs/README.md)
- [Quickstart](docs/quickstart.md)
- [Environment setup](docs/installation.md)
- [Configuration and multi-project support](docs/configuration.md)
- [Deployment](docs/deployment.md)
- [Project and Compose requirements](docs/project-requirements.md)
- [Environment diagnostics](docs/diagnostics.md)
- [Troubleshooting](docs/troubleshooting.md)
- [Core concepts and architecture](docs/concepts.md)
- [Images and application updates](docs/images-and-updates.md)

## Architecture

The application separates the Fyne user interface (`ui/`), WSL/containerd integration (`wsl/`), and Russian/English translations (`i18n/`). The containerd gRPC API is preferred for management operations; WSL and nerdctl provide fallback access. Caching, cache invalidation, tab lifecycle, BuildKit, and operation progress are covered in [Core Concepts](docs/concepts.md).
