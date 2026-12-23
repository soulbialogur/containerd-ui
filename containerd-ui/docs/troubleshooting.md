# Troubleshooting

## Access Model

The complete access architecture is described in [concepts.md](concepts.md). Use [diagnostics.md](diagnostics.md) for environment checks and commands.

## Alpine-Specific Issues

### OpenRC Service Management

Check and manage the runtime service with OpenRC:

```bash
# Check status
rc-service containerd status

# Start/stop/restart
rc-service containerd start
rc-service containerd stop
rc-service containerd restart
```

### Containerd Not Listening on 50051

On Alpine, containerd must be configured to listen on `0.0.0.0:50051`. Check the config:

```bash
cat /etc/containerd/config.toml | grep address
```

If the address is not set, create or update the config:

```bash
mkdir -p /etc/containerd
cat > /etc/containerd/config.toml <<'TOML'
version = 2
[grpc]
  address = "0.0.0.0:50051"
TOML
rc-service containerd restart
```

### BuildKit Not Starting

On Alpine, BuildKit requires the `/run/buildkit` directory:

```bash
mkdir -p /run/buildkit
chmod 777 /run/buildkit
rc-service buildkitd start
```

### Package Installation Fails

If `apk add` fails, update the repositories first:

```bash
apk update
apk add --no-cache <package-name>
```

### Shell Issues

Alpine uses `busybox ash` by default. If scripts fail with syntax errors, install bash:

```bash
apk add --no-cache bash
chsh -s /bin/bash
```

Then set `"shell": "bash"` in `config.json`.

## WSL Is Not Found

WSL and distribution checks are collected in [diagnostics.md](diagnostics.md). If the distribution is missing, install it using the instructions there.

## containerd or nerdctl Is Not Working

The complete set of checks for `containerd`, `nerdctl`, services, and the environment is in [diagnostics.md](diagnostics.md). After the basic checks, review the status and logs of the affected service.

## Compose Fails to Create a Container Because Its Name Is Already Used

An operation labeled **Build** can also start the Compose project after building its images. If image preparation succeeds but the operation then fails with an error similar to:

```text
name-store error
name "ai-chatbot-admin-panel-1" is already used by ID "<container-id>"
```

the failure is at container creation, not image compilation. Compose derives names from the project and service names, so the same project in the same containerd namespace uses the same container names on every run. A stale nerdctl name-store entry can block creation even when `nerdctl ps -a` does not show a container with that name.

Check the namespace and container before changing runtime metadata:

```sh
nerdctl --namespace=default ps -a
nerdctl --namespace=default inspect <container-id-from-error>
```

If the container exists, do not remove its name-store entry; inspect or remove the actual container using the normal nerdctl/Containerd UI workflow. Containerd UI checks for matching stale name-store entries after a container removal and deletes only entries that point to the removed container ID. If this error persists, or the container was never created and therefore cannot be removed from the UI, `inspect` reports that the ID does not exist, and `ps -a` does not list the conflicting name, check the exact name-store entry. The runtime directory below may differ; use the path from the installed nerdctl version and verify the ID from the error before removing anything:

```sh
entry=/var/lib/nerdctl/<runtime-hash>/names/default/<container-name-from-error>
cat "$entry"
```

Only when the entry contains exactly the ID from the error, and both checks above confirm the container is absent, manually remove that single stale entry:

```sh
rm -- "$entry"
```

Do not delete the whole `names` directory, runtime directory, or containerd data. If a stack operation may still be running in another Containerd UI process, wait for it to finish before checking or removing the entry. The UI serializes Compose starts for the same project and namespace to prevent concurrent creation attempts, but that does not automatically clean up stale metadata left by an earlier failed operation.

## BuildKit Will Not Start

First verify the installation using [installation.md](installation.md). For startup and diagnostic commands, see [diagnostics.md](diagnostics.md), which also includes manual startup options and service checks.

If BuildKit does not respond, inspect the Alpine system log when available:

```bash
doas tail -n 100 /var/log/messages
```

## Cannot Connect to containerd

Make sure `containerd` is running and available inside WSL:

```bash
wsl -d Alpine-ContainerdUI -- rc-service containerd status
wsl -d Alpine-ContainerdUI -- ss -lnt | grep 50051
```

If the port is not open, check whether it is blocked by a firewall or iptables. In most cases, starting the container runtime and running `nerdctl info` again resolves the issue.

## Ports 80/443 Are in Use

The port-checking logic and Windows/WSL conflict details are described in [deployment.md](deployment.md). For a quick diagnosis, use the commands in [diagnostics.md](diagnostics.md), then stop the process holding the port.

## Cloudflare token invalid

JWT format validation and remote Tunnel setup are described in [deployment.md](deployment.md). If the connector does not connect:

- check the `cloudflared` container logs from the Deployment tab;
- confirm the saved JWT belongs to the selected remotely-managed tunnel and has not been rotated;
- verify the tunnel is online in Cloudflare Dashboard;
- verify the Public Hostname points to the configured frontend service and port and its DNS record resolves.

## Project External Network Error

If the network from `deploy_network` is not found, first check [project-requirements.md](project-requirements.md), which explains the correct `external` block, service connections, and project root. To create the network locally, use:

```bash
nerdctl network create --driver bridge my-project-network
```

The Compose file must still declare the network correctly as external. Replace `my-project-network` with the value of `deploy_network`; otherwise deployment and routing will fail.

## The Compose File Has No Configured External Network

The correct declaration and an example are in [project-requirements.md](project-requirements.md), which also shows how to attach services to `deploy_network`.

## The Project Path Contains Spaces or Non-Latin Characters

The application supports these paths, but make sure WSL mounts the directory correctly. A typical Windows path looks like this:

```bash
/mnt/c/Users/User/OneDrive/Desktop/project
```

If the application cannot see the project, verify that the configured path uses the actual WSL format and that the directory was mounted correctly.

## The WSL Cache Is Full

Check these cache settings:

- `max_wsl_cache_size`
- `wsl_cache_cleanup_at`

You can clear the cache with the **Clear Cache** button or increase the limit in `config.json`. You can also remove old WSL data and refresh the state so the application builds a new cache.

If the cache fills up quickly, increase `max_wsl_cache_size` and adjust `wsl_cache_cleanup_at` to match the project size. These settings are applied dynamically during the next cleanup pass; the environment does not need to be recreated.

## Containers Die Seconds After Startup With No Error

Symptoms: containers start normally, report `Up`, then all of them disappear a few seconds later. `nerdctl ps -a` shows them back in `Created` or `Exited` state, `nerdctl logs` is empty or stops mid-startup, and there is no OOM kill in `dmesg`.

This is usually not a Docker, Compose, or application problem. WSL 2.6.x added automatic shutdown of idle distributions: `instanceIdleTimeout` defaults to `15000` ms. A detached (`-d`) container does **not** count as distribution activity — when the last `wsl.exe` session exits, WSL powers off the whole distribution about 15 seconds later, taking containerd and every container with it. Container logs stay silent because the entire VM stops instead of the containers failing.

Confirm it by checking whether `wsl -l -v` shows `Alpine-ContainerdUI` as `Stopped` after the containers disappear. This indicates the WSL distribution itself shut down, taking containerd and its containers with it.

Fix: disable the idle shutdown in `%UserProfile%\.wslconfig`:

```ini
[general]
instanceIdleTimeout=-1
```

Then apply it with a full restart of WSL:

```powershell
wsl --shutdown
```

and start the stack again. Keep a restart policy (`--restart always` or a Compose `restart:` policy) as a safety net, but it does not replace this fix: after an idle power-off, distributions only come back when something runs a `wsl.exe` command, so containers remain stopped until the next access.


## The Progress Bar Does Not Update

This is often caused by an inactive tab or enabled `economy_mode`. In this mode, inactive tabs pause updates, so the UI may look stuck while background operations continue. Make the tab active and temporarily disable `economy_mode` to diagnose the issue.

If automatic refresh works only on the active tab, check `economy_mode` and `auto_refresh_interval`. Temporarily disabling economy mode will show whether the issue is simply background updates being paused for inactive panels.

## An Operation Is Stuck

If an operation does not finish, click **Cancel**. Cancellation is cooperative: the application asks the operation to stop at a safe point through `cancelCh` rather than forcibly interrupting it. This can take a few seconds if a long command or WSL/containerd response is already in progress.

## The Application Cannot See the Project

Make sure `project_path` points to the project root rather than the `compose.yaml` file.

## Ports 80/443 Are in Use

The explanation and verification procedure are in [deployment.md](deployment.md). For a quick check, use the command from [diagnostics.md](diagnostics.md), then stop the conflicting process or service listening on ports 80/443.

## Traefik Will Not Start

For the complete deployment checklist, see [deployment.md](deployment.md) and [diagnostics.md](diagnostics.md). Check DNS, the `deploy_network`, the ACME email, and ports 80/443.

## Cloudflare Tunnel Does Not Work

Token and credential validation is described in [deployment.md](deployment.md). Basic CLI checks:

```bash
nerdctl ps
```

## The Compose Network Check Fails

Make sure the file contains:

```yaml
networks:
  my-project-network:
    external: true
    name: my-project-network
```

Also make sure the backend and frontend are attached to this network.

## Configuration Is Not Applied

Make sure `config.json` is next to `containerd-ui.exe`.

Restart the application after editing the file manually.

## Useful Commands

```powershell
wsl -d Alpine-ContainerdUI -- nerdctl ps -a
wsl -d Alpine-ContainerdUI -- nerdctl compose -f /path/to/compose.yaml config
```

## Application Logs

When the application is started from a command prompt, error, initialization, build, and deployment messages are printed to the console. This makes it easier to identify the failing stage and the unresponsive component.

Example:

```powershell
cd "C:\Users\User\OneDrive\Desktop\project"
.
\containerd-ui.exe
```

If the application crashes or hangs, check the console as well as the UI. It often reveals problems with WSL, the project path, the Compose file, BuildKit, or the Cloudflare token.

## If the Problem Persists

- review the deployment log in the application;
- check the Traefik / Cloudflared logs;
- verify that the project and its Compose file meet the network environment requirements.
