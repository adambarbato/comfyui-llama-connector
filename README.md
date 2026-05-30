# ComfyUI llama-swap Connector

Small reverse proxy for ComfyUI clients that open a websocket before submitting
`/prompt`.

For every request, including websocket upgrade requests, the shim first calls:

```text
http://127.0.0.1:8080/upstream/comfyui/system_stats
```

That short request makes `llama-swap` select the `comfyui` pseudo-model and
unload any resident LLM. The shim then forwards the original request directly to
ComfyUI at:

```text
http://127.0.0.1:8188
```

## Background

Many local AI workstations have one large GPU that is shared between text
generation and image generation. A large `llama.cpp` model can occupy most or
all available VRAM, and a ComfyUI workflow can need the same VRAM for diffusion,
vision, or image-editing models. If both stacks keep their models resident at
the same time, one of them often fails with an out-of-memory error.

`llama-swap` is useful as the central arbiter for this setup because it already
knows how to unload one `llama-server` process before loading another. ComfyUI is
different: restarting the whole ComfyUI process or container is usually too slow,
but ComfyUI can unload its models and free GPU memory while the app stays warm.

The intended arrangement is:

- ComfyUI runs persistently on `127.0.0.1:8188`.
- `llama-swap` exposes ComfyUI as a pseudo-model named `comfyui`.
- Switching from an LLM to ComfyUI unloads the LLM and frees VRAM.
- Switching away from ComfyUI calls ComfyUI's `/api/free` endpoint instead of
  stopping the ComfyUI process.
- Client apps use this shim on `127.0.0.1:8190`.

The shim exists because some ComfyUI clients open `/ws` before submitting
`/prompt`. A websocket is a long-lived request, so it is a poor first request to
send through `llama-swap` when a model switch may be required. This shim performs
a short HTTP warmup request through `llama-swap` first, then proxies the real
ComfyUI request directly to the warm ComfyUI service.

## Run

```bash
go run . -listen :8190
```

Point ComfyUI clients at port `8190`:

```text
HTTP: http://127.0.0.1:8190
WS:   ws://127.0.0.1:8190/ws
```

## Options

Flags and matching environment variables:

```text
-listen          SHIM_LISTEN             default :8190
-target          COMFYUI_TARGET          default http://127.0.0.1:8188
-warmup          LLAMASWAP_WARMUP_URL    default http://127.0.0.1:8080/upstream/comfyui/system_stats
-warmup-timeout  WARMUP_TIMEOUT          default 300s
```

Build a static-ish local binary:

```bash
go build -o comfyui-llamaswap-connector .
```

## Docker

Build locally:

```bash
docker build -t comfyui-llamaswap-connector .
```

Run on a Linux host where ComfyUI and llama-swap are published on the host:

```bash
docker run --rm \
  --name comfyui-llamaswap-connector \
  --add-host host.docker.internal:host-gateway \
  -p 8190:8190 \
  -e COMFYUI_TARGET=http://host.docker.internal:8188 \
  -e LLAMASWAP_WARMUP_URL=http://host.docker.internal:8080/upstream/comfyui/system_stats \
  comfyui-llamaswap-shim
```

With the GitHub Actions workflow in this repo, pushes to `main` and `v*` tags
publish:

```text
ghcr.io/adambarbato/comfyui-llamaswap-connector
```

## Example: ComfyUI and llama-swap together

This setup keeps ComfyUI warm on `127.0.0.1:8188`, lets `llama-swap` arbitrate
GPU residency, and exposes this shim on `127.0.0.1:8190` for ComfyUI API
clients.

Client apps should use:

```text
HTTP: http://127.0.0.1:8190
WS:   ws://127.0.0.1:8190/ws
```

`llama-swap` still controls switching. The shim only ensures the first request
is a short HTTP warmup request before websocket or `/prompt` traffic reaches
ComfyUI.

### llama-swap config

Example `config.yaml`:

```yaml
healthCheckTimeout: 300

models:
  comfyui:
    proxy: http://host.docker.internal:8188
    checkEndpoint: /system_stats

    # ComfyUI is already running under compose/systemd. This is only a
    # llama-swap lifecycle sentinel for arbitration.
    cmd: tail -f /dev/null

    # Unloading the pseudo-model frees ComfyUI model VRAM, then stops the
    # sentinel process so llama-swap can transition back to stopped.
    cmdStop: >
      sh -lc 'curl -fsS -X POST http://host.docker.internal:8188/api/free
      -H "Content-Type: application/json"
      -d "{\"unload_models\":true,\"free_memory\":true}" || true;
      kill -TERM ${PID} 2>/dev/null || true'

  large-llm:
    proxy: http://127.0.0.1:9999
    checkEndpoint: /health
    cmd: |
      llama-server
      -m /models/your-model.gguf
      --host 0.0.0.0
      --port 9999
      --n-gpu-layers 999
```

### Docker Compose

Example `docker-compose.yaml` for `llama-swap` plus the connector:

```yaml
services:
  llamaswap:
    image: ghcr.io/mostlygeek/llama-swap:cuda
    volumes:
      - ./:/models
      - ./config.yaml:/app/config.yaml
    extra_hosts:
      - "host.docker.internal:host-gateway"
    ports:
      - "8080:8080"
    runtime: nvidia
    deploy:
      resources:
        reservations:
          devices:
            - driver: nvidia
              device_ids: ["0"]
              capabilities: [gpu]
    command:
      - --watch-config

  comfyui-connector:
    image: ghcr.io/adambarbato/comfyui-llamaswap-connector:latest
    extra_hosts:
      - "host.docker.internal:host-gateway"
    ports:
      - "8190:8190"
    environment:
      COMFYUI_TARGET: http://host.docker.internal:8188
      LLAMASWAP_WARMUP_URL: http://llamaswap:8080/upstream/comfyui/system_stats
      WARMUP_TIMEOUT: 300s
    depends_on:
      - llamaswap
```

Run ComfyUI separately so it stays warm. For example, expose it on the host:

```bash
docker run --rm \
  --name comfyui \
  --gpus all \
  -p 8188:8188 \
  your-comfyui-image \
  python main.py --listen 0.0.0.0 --preview-method latent2rgb
```

The important part is that `llama-swap` and the shim can both reach ComfyUI at
`http://host.docker.internal:8188`.
