# Domain Deployment

## Pre-Deployment Checks

Before deployment starts, the application runs a set of checks automatically. You can also run them manually from the UI for diagnosis.

### Check Tools

Checks that the required components are available:

- `nerdctl`;
- `containerd`;
- `buildctl`.

### Check Ports 80/443

Checks whether ports `80` and `443` are available and whether WSL or Windows has a conflict. The check covers both the Linux environment and a host-level TCP dial. This matters because services such as IIS may listen on Windows and block Traefik even when WSL shows no conflict.

### Check DNS

Checks that the domain resolves. For Cloudflare Tunnel, the Public Hostname and its DNS record must already exist; the record should point to the Tunnel, not directly to the server. The result is cached for 30 seconds.

### General Behavior

These checks run automatically before deployment, but you can also run them manually to diagnose problems before the proxy starts. If a requirement is not met, the application shows a warning and blocks deployment until the environment is fixed.

The complete set of environment checks and commands is available in [diagnostics.md](diagnostics.md).

## Supported Options

The application supports two deployment methods:

- Traefik + Let's Encrypt
- Cloudflare Tunnel

The container access architecture and WSL fallback are described in [concepts.md](concepts.md). For deployment, the important point is that gRPC is the primary path and WSL is the reliable fallback. Deployment settings and paths are stored in `config.json` next to `containerd-ui.exe`.

## 1. Prepare the Project

The project must contain `compose.yaml` or `docker-compose.yml` before deployment.

The complete project requirements are in [project-requirements.md](project-requirements.md), including `deploy_network`, service connections, and the project root. The list below covers only the conditions critical for deployment.

### Project Requirements

- `compose.yaml` or `docker-compose.yml` must exist;
- the network from `deploy_network` must be declared with `external: true` and the matching `name`;
- the services from `deploy_service_backend` and `deploy_service_frontend` must be attached to this network;
- service internal ports must be correct;
- the domain DNS must match the selected proxy mode;
- the project must be run from the root containing the Compose file.

## 2. Choose a Proxy

The Deployment tab lets you choose one of these modes:

### Traefik + Let's Encrypt

Suitable for standard domain publishing.

Requirements:

- ports 80 and 443 are available;
- a valid Let's Encrypt email is configured;
- the domain DNS points to the server.

### Cloudflare Tunnel

Suitable when you do not want to expose ports 80/443 directly on the server.

Requirements:

- a remotely-managed Cloudflare Tunnel and its JWT connector token;
- a Public Hostname configured in the Cloudflare Dashboard;
- the hostname resolves in DNS before running the deployment check.

## 3. Configure Routes

Specify:

- the domain, for example `example.com`;
- the backend prefix, for example `/api`;
- which services to publish: backend, frontend, or both.

### Routing Notes

- Traefik matches the configured backend prefix and forwards the original path unchanged; this is required because this project's backend endpoints include `/api`;
- Cloudflare Tunnel forwards the path unchanged; when routed to this project's configured frontend service, Nginx forwards API requests to the backend.

For other projects, configure path rewriting at their origin if needed. Neither the direct Traefik backend route nor a remotely-managed Cloudflare Public Hostname strips the prefix automatically.

## 4. Pre-Deployment Diagnostics

Before deployment starts, the application runs pre-deployment diagnostics. They are available through dedicated buttons and are used both before deployment and during manual environment checks.

For the complete set of commands and checks, see [diagnostics.md](diagnostics.md). It covers WSL, ports, DNS, tools, and the configured network.

### Check Tools Button

Checks that all required components are available:

- `nerdctl`;
- `containerd`;
- `buildctl`.

If a component is missing, the application shows a clear message and blocks deployment until the environment is fixed.

### Check Ports 80/443 Button

Checks whether ports `80` and `443` are in use. This is critical for Traefik, which needs the standard HTTP/HTTPS ports. Deployment is blocked until an occupied port is freed. The check also dials `localhost` to detect Windows services such as IIS that may not be visible from WSL.

### Check DNS Button

Checks that the domain resolves. For Cloudflare Tunnel, configure its Public Hostname and DNS record in Cloudflare first. The result is cached for 30 seconds to avoid repeated DNS requests during deployment retries.

### Pre-Deployment Check Flow

Before deployment, the application checks:

- domain DNS; the result is cached for 30 seconds;
- whether ports `80/443` are available for Traefik;
- required tools: `nerdctl`, `containerd`, and `buildctl`;
- the `deploy_network` declaration in the Compose file;
- that the services exist and use the configured internal ports.

### Project External Network

The network from `deploy_network` must exist and be declared as external in the Compose file. The full example and connection rules are in [project-requirements.md](project-requirements.md). If the network is missing, the application will try to create it, but the Compose file must still meet the requirements or deployment may fail.

This repository's Compose project name is `ai-chatbot`, so its default deployment network is `ai-chatbot_default`. If the Containerd UI has a custom `deploy_network` value, set it to `ai-chatbot_default` or update the Compose network name to match.

Before exposing the site, create or update the ignored root `.env`:

- set `DOMAIN` to the same hostname entered in the Deployment tab;
- set strong `SECRET_KEY` and `ADMIN_SECRET_KEY` values in the ignored `backend/config/.env` file;
- set `POSTGRES_PASSWORD` and `DATABASE_URL` to `postgres:5432/chatbot_db` using the same database password;
- URL-encode special characters in the database URL password;
- if the Postgres data volume already exists, rotate the database user's password inside PostgreSQL as well: `POSTGRES_PASSWORD` only initializes a new volume.

The Compose configuration runs the backend in production mode, requires database credentials instead of embedding them in the Compose file, and binds local development ports only to `127.0.0.1`. Do not use `0.0.0.0/0` for `ADMIN_ALLOWED_IPS`.

## 5. Cloudflare Tunnel

Containerd UI uses a remotely-managed Tunnel. In Cloudflare Dashboard:

1. Go to **Zero Trust → Networks → Tunnels**, create or select a tunnel.
2. Open **Configure → Install connector** and copy the JWT connector token.
3. Add a Public Hostname with the same hostname entered in the Deployment tab and point it to the frontend service and port shown by the app's Cloudflare hint. The tunnel container and the application services share the external `deploy_network`.
4. Save the JWT in the Deployment tab using **Save Token**. The application stores it in `.containerd-data/cloudflare/tunnel-token`, excluded from Git and mounted read-only into the connector container.
5. Run the DNS check and deploy. The UI checks JWT structure locally; Cloudflare validates its authenticity when the connector connects.

This project already routes API requests through Nginx in the frontend container, so point the Public Hostname at the configured frontend service rather than routing directly to the backend. Create the Public Hostname before deployment so DNS resolves during the pre-deployment check. The UI does not create or edit Cloudflare Dashboard routes.

The connector runs in its own `cloudflared` container; a separate `cloudflared` executable in WSL is not required.

## 6. After Deployment

Deployment proceeds in this order:

1. the proxy (`Traefik` or the Cloudflare Tunnel connector) starts;
2. its startup and network initialization are verified;
3. the project services start;
4. the application checks their status with `nerdctl compose ps`;
5. if services fail to start or become unavailable, the application rolls back automatically.

Before building the project, the application can also manage `buildkitd` automatically. It starts an inactive daemon and may stop it afterward if this session started it. This removes the need to start `buildkitd` manually before every build.

Additionally:

- Traefik stores certificates in a containerd named volume with file permissions set to `0600`; this avoids Windows/OneDrive bind-mount permission issues;
- Cloudflare runs the remote tunnel connector in a separate container;
- the logs show the operation result;
- on failure, the application can roll back and stop the active proxy.

## 7. Rollback

If service startup fails, the application:

- stops the proxy container (Traefik or cloudflared);
- removes the proxy container;
- restores the original system state.

Rollback cleans up only the proxy part of the deployment and does not remove the project. The project's core infrastructure is preserved; only the external proxy layer is reverted.

## 8. Proxy Logs

The UI includes a Proxy Logs button that shows the last 200 lines from the proxy container. This helps diagnose Traefik or Cloudflare Tunnel issues without opening the container manually. Logs include initialization, TLS/HTTP errors, routing problems, and tunnel status.

## 9. Deployment Files

The project root contains a `.containerd-data/` directory with subdirectories for common deployment artifacts:

```text
.containerd-data/
├── traefik/
│   └── dynamic.yml
├── cloudflare/
│   └── tunnel-token
├── cloudflare-compose.yaml
├── traefik-compose.yaml
└── ...
```

Traefik's ACME certificate state is stored in a named containerd volume (not in the Windows project directory) so its required `0600` permissions are preserved. This keeps proxy configuration and Compose files separate from the main project and makes rollback straightforward.

## 10. Practical Tips

- use a real email address for Let's Encrypt;
- verify the backend/frontend names in Compose;
- verify the services' internal ports;
- always free ports 80 and 443 for Traefik;
- use a remote Tunnel JWT token, not a locally-managed credentials JSON file;
- always verify that the network specified by `deploy_network` exists before deployment.

For troubleshooting details, see [Troubleshooting](troubleshooting.md).
