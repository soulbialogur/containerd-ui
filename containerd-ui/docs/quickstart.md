# Quickstart

## Runtime Stack

The supported quickstart path is Windows 10/11 with the bundled `Alpine-ContainerdUI` distro in WSL2, OpenRC, containerd, nerdctl, and BuildKit.

## 1. Install the Prerequisites

Make sure WSL2 is enabled on Windows, then run `dist\Alpine-ContainerdUI-Setup.exe` to import the bundled runtime image.

```powershell
wsl --list --verbose
```

After installation, verify that WSL and the Linux environment are available:

```powershell
wsl --list --verbose
```

The complete set of container environment and service checks is in [diagnostics.md](diagnostics.md).

## 2. Install the Minimum Components

The following are preinstalled in `Alpine-ContainerdUI`:

- containerd
- nerdctl
- buildkitd

The container access model and fallback behavior are described in [concepts.md](concepts.md). For a first run, remember that the containerd gRPC API is the primary path and WSL + nerdctl is the fallback.

Verify the runtime:

```powershell
wsl -d Alpine-ContainerdUI -- nerdctl info
wsl -d Alpine-ContainerdUI -- buildctl --version
```

For detailed BuildKit installation, see [installation.md](installation.md). For diagnostics and manual startup, see [troubleshooting.md](troubleshooting.md).

## 3. Install Build Tools

Go, MinGW-w64, and OpenGL development files are also included in the bundled distro for source builds.

## 4. Build the Application

From PowerShell in the repository root, start the bundled distro:

```powershell
wsl -d Alpine-ContainerdUI
```

In the opened distro shell, change to the repository's WSL mount path (under `/mnt/<drive>/...`), then run:

```bash
sh containerd-ui/build.sh
```

The build produces `containerd-ui/dist/containerd-ui.exe`. The icon is embedded in the executable.

## 5. Start the Application

```powershell
Start-Process .\containerd-ui\dist\containerd-ui.exe
```

## 6. Set the Project Path

After starting the application, open the Settings tab and select the project root containing `compose.yaml` or `docker-compose.yml`.

### Choosing the Interface Language

The interface language is configured in the Settings tab, in the **Interface Language** card at the top of the page. **Русский** is the default; **English** is also available. The selection is saved automatically and applied after an application restart. See [Interface Language](README.md#interface-language) for details.

### Adding Multiple Projects

The application supports multiple projects. You can add, rename, and switch between them from the **Project Management** card in the Settings tab:

1. Click **Add Project** and select the project folder.
2. The newly added project is activated automatically.
3. To switch to another project, click it in the list.
4. You can rename projects with a custom name or leave it empty to use the folder name.

Supported path formats:

- Windows: `C:\Users\User\...`
- WSL: `/mnt/c/Users/User/...`

This step is required before building or deploying. Without a project path, the application cannot locate the project or start its containers.

> Important: [project-requirements.md](project-requirements.md) defines the requirements for the external `deploy_network`, the Compose file, and the project root. It is the authoritative reference for a valid deployment.

## 7. Check Component Status

Open the Status tab and make sure the main components are working: WSL, containerd, BuildKit, nerdctl, and Cloudflare Tunnel if needed.

The corresponding icons should be green. If any component is inactive, fix the environment first, then build the project. For all checks and commands, see [diagnostics.md](diagnostics.md).

> For the architecture and overall application behavior, see [concepts.md](concepts.md).

### Resource-Saving Mode

When `economy_mode` is enabled, inactive tabs pause background updates. This reduces CPU, WSL, and containerd usage. See [concepts.md](concepts.md) for details about tab lifecycle behavior.

## 8. Run the Project for the First Time

In the Containers tab, click Build to start the project for the first time. After the build, check that:

- the containers started;
- the services are attached to the correct network;
- the backend and frontend are reachable on their internal ports.

The build uses [configuration.md](configuration.md) and applies settings such as `squash_layers`, `compression`, `max_parallelism`, `buildkit_cache_ttl`, and `buildkit_max_size`. [concepts.md](concepts.md) describes BuildKit, progress reporting, and cancellation in detail.

### Local Admin Panel

The project Compose file also includes the local `admin-panel` service. Before
building the stack, install its vendored PostgreSQL driver and add separate
random `ADMIN_SIGNING_KEY` and `ADMIN_INTERNAL_SECRET` values to the repository
root `.env` file. The vendor directory is intentionally not committed; setup
instructions are in [admin-panel/README.md](../../admin-panel/README.md).

Click **Build** in the Containers tab, then start the project. Open
`http://127.0.0.1:8765`; the admin service uses host networking to call the
backend's loopback-only internal actions, and its HTTP server binds only to
localhost.

## 9. Deploy if Needed

To publish the project on a domain, open the Deployment tab and choose:

- the domain;
- whether HTTPS is enabled;
- backend, frontend, or both;
- the backend prefix;
- a proxy: Traefik or Cloudflare.

Before deployment, the application runs pre-deployment checks for:

- DNS and domain validity;
- whether ports `80` and `443` are in use;
- required tools (`nerdctl`, `buildkitd`, and so on);
- routing and network configuration.

These checks help find problems before the proxy starts and reduce the risk of a broken deployment.

Important:

- Traefik requires ports `80` and `443` to be available;
- Cloudflare Tunnel uses a remotely-managed JWT token and a Public Hostname configured in Cloudflare Dashboard;
- save the token through the deployment settings; Containerd UI runs the connector in a container.
- configure the Cloudflare Public Hostname for the entered domain and route it to the frontend service and port shown in the Deployment tab before running DNS checks.

See [project-requirements.md](project-requirements.md) for project and network requirements, and [diagnostics.md](diagnostics.md) for environment checks and commands.

## 10. Manage Containers

### Sorting Images and Volumes

Click a column header in the Images or Volumes tab to sort by that field. Click it again to reverse the order. Size columns are sorted by their numeric byte size, not alphabetically.

### Bulk Operations

The Containers tab supports bulk operations:

- Use the checkbox in each row to select any subset of containers, such as 3 out of 10. **Select all** selects every listed container; **Clear selection** clears both the checkboxes and the focused row.
- **Start**, **Stop**, **Restart**, and **Remove** apply to the checked containers when any are selected.
- With no selection, **Start** starts all stopped containers, **Stop** stops all running containers, and **Restart** or **Remove** apply to all matching containers after confirmation.

The selected count is shown above the list. Starting only affects stopped selected containers; stopping and restarting only affect running selected containers.

Bulk operations use `runContainerOperations` and a worker pool limited by `container_operation_concurrency`. This setting controls how many starts, stops, and removals run at once, reducing WSL/containerd load.

### Clear Logs

The Logs tab has a **Clear Logs** button. It truncates the container log file to zero bytes without deleting the file, saving disk space while keeping the same log path.

### Resource-Saving Mode

When `economy_mode` is enabled, automatic refresh runs only for the active tab. Inactive panels do not request background state, reducing CPU, WSL, and containerd usage.

In short, updates pause while a tab is inactive, avoiding unnecessary requests to WSL/containerd.

## 11. If Something Does Not Work

Start by checking that:

- WSL is installed and running;
- the active project contains a Compose file;
- services and ports are configured correctly;
- ports 80 and 443 are available;
- DNS is configured for the selected proxy (Cloudflare DNS should point to the Tunnel);
- the Cloudflare token is valid and saved correctly;
- the required tools (`buildkitd`, `nerdctl`) are available.

For detailed troubleshooting, see [Troubleshooting](troubleshooting.md), [Deployment](deployment.md), and [Configuration](configuration.md).
