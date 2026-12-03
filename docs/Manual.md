# NychieLabs & Nychie-Nova Appliance: Master API Manual

> **Appliance Hardware**: Lenovo Tab 7 Essential (`TB-7304F`, Android 7.0 / API 24, MT8167D Quad-Core 1.3GHz, 1 GB RAM, 30 GB MicroSD)  
> **Server Runtime**: NychieLabs Core Server v3.2 (`nychie-labs`, `linux/arm64` single binary)  
> **Protocol**: HTTP/1.1 REST & JSON RPC  
> **Default Port**: `8080` (Internal), `8081` (Local AI Inference)

---

## 1. Network Ingress & Base URLs

All endpoints can be accessed either directly across the local Wi-Fi network or globally via the encrypted zero-trust edge gateway:

| Ingress Mode | Base URL | Typical Latency | Description |
| :--- | :--- | :--- | :--- |
| **Local LAN** | `http://192.168.1.100:8080` | `~15 ms` | Direct subnet communication |
| **Public HTTPS Gateway** | `https://itsjustayush-tab.fs.kg` | `~250 ms` | Global Vercel Edge $\rightarrow$ Cloudflare Tunnel |
| **Cloudflare Shield** | `https://fusionos-tab.info-cometlabs.workers.dev` | `~200 ms` | Direct Cloudflare Worker KV Ingress |

> [!NOTE]
> All endpoints support CORS (`Access-Control-Allow-Origin: *`) and return `application/json` responses unless streaming raw binary files.

---

## 2. Telemetry & Core Device APIs

### `GET /api/status`
Fetches complete live hardware telemetry, memory distribution, battery metrics, thermals, and storage margins.

* **Method**: `GET`
* **Response** (`200 OK`):
```json
{
  "battery_pct": 91,
  "battery_status": "Not Charging",
  "battery_temp": 270,
  "ram_total_mb": 966,
  "ram_used_mb": 588,
  "ram_avail_mb": 378,
  "load_avg": "0.15 0.22 0.18 2/896 15367",
  "uptime": "27d 19h 24m 22s",
  "uptime_secs": 2402662.83,
  "disk_free_mb": 401,
  "disk_total_mb": 3339,
  "sd_free_mb": 30326,
  "sd_total_mb": 30428,
  "sd_mounted": true
}
```
* **cURL Example**:
```bash
curl -s https://itsjustayush-tab.fs.kg/api/status
```

---

### `POST /api/exec`
Executes safe bash/shell commands inside the tablet's Termux Linux environment with a hard 15-second timeout and process supervisor guards.

* **Method**: `POST`
* **Headers**: `Content-Type: application/json`
* **Request Body**:
```json
{
  "cmd": "uname -a && uptime"
}
```
* **Response** (`200 OK`):
```json
{
  "output": "Linux localhost 3.18.35+ #1 SMP PREEMPT aarch64 Android\n 20:30:15 up 27 days, 19:24, 0 users, load average: 0.18, 0.22, 0.19\n"
}
```
* **cURL Example**:
```bash
curl -s -X POST https://itsjustayush-tab.fs.kg/api/exec \
  -H "Content-Type: application/json" \
  -d '{"cmd": "free -m"}'
```

---

### `GET /api/theme` & `POST /api/theme`
Queries or hot-switches the active visual clock face on the tablet's native `DeskClock` ambient display.

* **Supported Themes**: `nothing` (Nothing OS dot-matrix), `flip` (Mechanical flip cards)
* **Query Themes**: `GET /api/theme`
  ```bash
  curl -s https://itsjustayush-tab.fs.kg/api/theme
  ```
* **Switch Theme**: `POST /api/theme` (via JSON body or query param `?theme=nothing|flip`)
  ```bash
  curl -s -X POST "https://itsjustayush-tab.fs.kg/api/theme?theme=flip" \
    -H "Content-Type: application/json" \
    -d '{"theme": "flip"}'
  ```
* **Response**: `{"status": "applied", "theme": "flip"}`

---

### `GET /api/speak` & `POST /api/speak`
Speaks a sentence out loud through the tablet's physical speakers using intelligent dual-engine selection: Google Neural TTS (when online) or 100% offline `eSpeak`.

* **Request Parameters**:
  * `text` (*string, required*): The sentence to pronounce.
  * `mode` (*string, optional*): `"neural"` (default) or `"offline"`.
  * `lang` (*string, optional*): Language code (e.g. `"en"`, `"hi"`).
* **cURL Example (GET)**:
```bash
curl -s "https://itsjustayush-tab.fs.kg/api/speak?text=Desk+appliance+operational&mode=neural"
```
* **cURL Example (POST)**:
```bash
curl -s -X POST https://itsjustayush-tab.fs.kg/api/speak \
  -H "Content-Type: application/json" \
  -d '{"text": "Security alert detected at front door.", "mode": "offline"}'
```
* **Response**:
```json
{
  "success": true,
  "mode": "neural",
  "message": "Desk appliance operational"
}
```

---

### `POST /api/webhook`
Universal webhook ingest endpoint. Automatically parses GitHub push/release events, Vercel deployments, Stripe alerts, or custom automation payloads. It wakes the screen, displays a toast, alters the clock face, and announces the event aloud.

* **Headers**: `Content-Type: application/json`, optional `X-GitHub-Event: push`
* **Custom Request Body**:
```json
{
  "event": "build_success",
  "title": "CI/CD Pipeline",
  "message": "DeskClock v3.1 successfully deployed to production.",
  "theme": "nothing",
  "speak": "Build succeeded. Deploying to edge.",
  "workflow": "morning_briefing"
}
```
* **cURL Example**:
```bash
curl -s -X POST https://itsjustayush-tab.fs.kg/api/webhook \
  -H "Content-Type: application/json" \
  -d '{"title": "Alert", "message": "Server restarted", "theme": "flip", "speak": "System recovered"}'
```

---

### `GET /api/config` & `POST /api/config`
Reads or updates live appliance configuration keys (e.g. default brightness, alarm tones, quiet hours).

* **Get Configuration**: `GET /api/config`
* **Update Configuration**:
```bash
curl -s -X POST https://itsjustayush-tab.fs.kg/api/config \
  -H "Content-Type: application/json" \
  -d '{"idle_theme": "nothing", "auto_dim_at_night": true}'
```

---

## 3. Physical Hardware Actuator & Agent Bridge

The actuator engine exposes the tablet's physical peripherals to autonomous agents (Claude, Manus, GPT, or Nychie Core) through structured function calling.

### `GET /api/actuator/catalog`
Returns the complete OpenAPI / JSON Tool Schema specification defining all hardware capabilities for LLM function calling.

* **cURL Example**:
```bash
curl -s https://itsjustayush-tab.fs.kg/api/actuator/catalog
```

---

### `POST /api/actuator/exec`
Directly triggers a physical hardware actuator or sensor tool.

* **Headers**: `Content-Type: application/json`
* **Request Format**:
```json
{
  "tool": "TOOL_NAME",
  "arguments": { "ARG_NAME": "VALUE" }
}
```

#### Available Actuator Tools:

#### 1. Camera Snapshot (`take_photo`)
Captures a still image from the front (facing user) or rear camera, waits for the asynchronous MediaTek HAL buffer flush, and archives it to the 30GB external SD card.
```bash
curl -s -X POST https://itsjustayush-tab.fs.kg/api/actuator/exec \
  -H "Content-Type: application/json" \
  -d '{"tool": "take_photo", "arguments": {"camera": "front", "resolution": "medium"}}'
```
* **Response**:
```json
{
  "success": true,
  "tool": "take_photo",
  "result": {
    "camera": "front",
    "file_path": "/storage/6328-1917/camera/snap_20261120_204510.jpg",
    "file_size_bytes": 196473,
    "timestamp": "20261120_204510",
    "download_url": "/download?path=/storage/6328-1917/camera/snap_20261120_204510.jpg"
  }
}
```

#### 2. Microphone Audio Recording (`record_audio`)
Records ambient room audio into an AAC/M4A file on the 30GB SD card.
```bash
curl -s -X POST https://itsjustayush-tab.fs.kg/api/actuator/exec \
  -H "Content-Type: application/json" \
  -d '{"tool": "record_audio", "arguments": {"duration_seconds": 5}}'
```
* **Response**:
```json
{
  "success": true,
  "tool": "record_audio",
  "result": {
    "duration_seconds": 5,
    "file_path": "/storage/6328-1917/audio/mic_20261120_204612.m4a",
    "file_size_bytes": 5573,
    "download_url": "/download?path=/storage/6328-1917/audio/mic_20261120_204612.m4a"
  }
}
```

#### 3. Voice Announcement (`speak_text`)
```bash
curl -s -X POST https://itsjustayush-tab.fs.kg/api/actuator/exec \
  -H "Content-Type: application/json" \
  -d '{"tool": "speak_text", "arguments": {"text": "Incoming visitor at the front desk.", "mode": "neural"}}'
```

#### 4. Sound Effect Chime (`play_sound`)
Plays audio alert chimes without synthetic speech.
* `sound_type`: `"chime"`, `"beep"`, `"alarm"`, `"sonar"`, `"click"`
```bash
curl -s -X POST https://itsjustayush-tab.fs.kg/api/actuator/exec \
  -H "Content-Type: application/json" \
  -d '{"tool": "play_sound", "arguments": {"sound_type": "chime"}}'
```

#### 5. Screen Power & Brightness (`set_display_state`)
Controls backlight brightness ($0 - 255$) and wakes the screen from sleep.
```bash
curl -s -X POST https://itsjustayush-tab.fs.kg/api/actuator/exec \
  -H "Content-Type: application/json" \
  -d '{"tool": "set_display_state", "arguments": {"wake": true, "brightness": 128}}'
```

#### 6. Switch Visual Theme (`set_clock_theme`)
```bash
curl -s -X POST https://itsjustayush-tab.fs.kg/api/actuator/exec \
  -H "Content-Type: application/json" \
  -d '{"tool": "set_clock_theme", "arguments": {"theme": "cyberpunk"}}'
```

#### 7. Sensor & Battery Telemetry (`get_device_status`)
```bash
curl -s -X POST https://itsjustayush-tab.fs.kg/api/actuator/exec \
  -H "Content-Type: application/json" \
  -d '{"tool": "get_device_status", "arguments": {"include_logs": true}}'
```

#### 8. Local Subnet ARP Scan (`scan_local_network`)
```bash
curl -s -X POST https://itsjustayush-tab.fs.kg/api/actuator/exec \
  -H "Content-Type: application/json" \
  -d '{"tool": "scan_local_network", "arguments": {"subnet": "192.168.1.0/24"}}'
```

---

## 4. On-Device AI Engine (Nychie-Nano / llama.cpp)

The appliance runs a continuous local LLM engine (`llama-server`) on port `8081` using ARM64 NEON vectorized kernels.

### `GET /api/ai/status`
Checks the live status, PID, resident RAM (RSS), and thread allocation of the local model daemon.

* **Response**:
```json
{
  "online": true,
  "engine": "llama.cpp (ARM64 NEON)",
  "model": "SmolLM2-135M-Instruct (Q4_K_M)",
  "model_path": "/storage/6328-1917/models/SmolLM2-135M-Instruct-Q4_K_M.gguf",
  "model_size_mb": 101,
  "context_len": 512,
  "threads": 4,
  "port": 8081,
  "process_pid": 14388,
  "ram_rss_mb": 112.4,
  "ram_avail_mb": 378
}
```

---

### `POST /api/ai/chat`
Performs natural language inference. **Key Feature**: If the prompt requests a physical task, the model emits a `<tool_call>` which the Go server automatically parses, executes against the hardware, and returns the result in `tool_executed` and `tool_result`.

* **Request Body**:
```json
{
  "prompt": "Take a photo of who is in front of the tablet right now.",
  "max_tokens": 128,
  "temperature": 0.1,
  "speak_result": false
}
```
* **Response**:
```json
{
  "success": true,
  "response": "<tool_call>\n{\"name\": \"take_photo\", \"arguments\": {\"camera\": \"front\"}}\n</tool_call>",
  "model": "nychie-nano",
  "prompt_tokens": 142,
  "completion_tokens": 28,
  "prompt_speed_tps": 42.1,
  "comp_speed_tps": 9.4,
  "duration_ms": 3150,
  "spoken": false,
  "tool_executed": "take_photo",
  "tool_result": {
    "camera": "front",
    "file_path": "/storage/6328-1917/camera/snap_20261120_204510.jpg",
    "file_size_bytes": 196473,
    "download_url": "/download?path=/storage/6328-1917/camera/snap_20261120_204510.jpg"
  }
}
```

---

### `POST /api/ai/control`
Manages the lifecycle of the background `llama-server` process.
* **Actions**: `"restart"`, `"stop"`, `"start"`
```bash
curl -s -X POST https://itsjustayush-tab.fs.kg/api/ai/control \
  -H "Content-Type: application/json" \
  -d '{"action": "restart"}'
```

---

## 5. Automation & Workflows API

### `GET /api/automation/workflows`
Returns the catalog of registered multi-step automation sequences.

* **Built-in Workflows**:
  * `morning_briefing`: Wakes display, applies `nothing` theme, announces time, date, and battery status.
  * `night_mode`: Applies `flip` theme, sets brightness to 5, plays chime.
  * `system_health_check`: Inspects thermals, free RAM, and storage health.
  * `cloud_backup`: Compresses SQLite databases, Termux configs, and system logs to the 30GB SD card.
  * `network_ping`: Verifies connectivity to router `192.168.1.1` and `1.1.1.1`.
  * `security_audit`: Audits open sockets and process lists.

---

### `POST /api/automation/run`
Executes an automation workflow synchronously.
```bash
curl -s -X POST https://itsjustayush-tab.fs.kg/api/automation/run \
  -H "Content-Type: application/json" \
  -d '{"workflow": "morning_briefing"}'
```

---

### `GET /api/schedule` & `POST /api/schedule` & `DELETE /api/schedule`
Registers recurring background automation jobs.

* **Add Schedule**:
```bash
curl -s -X POST https://itsjustayush-tab.fs.kg/api/schedule \
  -H "Content-Type: application/json" \
  -d '{"workflow": "system_health_check", "interval_sec": 3600, "name": "Hourly Health Check"}'
```
* **List Schedules**: `GET /api/schedule`
* **Delete Schedule**: `DELETE /api/schedule?id=sched_1732112400`

---

### `GET /api/queue` & `POST /api/queue`
Lightweight asynchronous task queue for non-blocking operations.
* **Enqueue Task**:
```bash
curl -s -X POST https://itsjustayush-tab.fs.kg/api/queue \
  -H "Content-Type: application/json" \
  -d '{"type": "backup", "payload": {"target": "sdcard"}}'
```

---

## 6. Database (SQLite & Key-Value) APIs

### `POST /api/db/sql`
Executes SQL queries against persistent SQLite databases stored in `/storage/6328-1917/database/` (default: `app.db`).

* **Create Table / Insert Data**:
```bash
curl -s -X POST https://itsjustayush-tab.fs.kg/api/db/sql \
  -H "Content-Type: application/json" \
  -d '{"query": "CREATE TABLE IF NOT EXISTS notes (id INTEGER PRIMARY KEY, title TEXT, content TEXT); INSERT INTO notes (title, content) VALUES (\"Todo\", \"Review AI training logs\");"}'
```

* **Select / Read Data**:
```bash
curl -s -X POST https://itsjustayush-tab.fs.kg/api/db/sql \
  -H "Content-Type: application/json" \
  -d '{"query": "SELECT * FROM notes;"}'
```
* **Response**:
```json
{
  "success": true,
  "db": "app.db",
  "rows": [
    {"id": 1, "title": "Todo", "content": "Review AI training logs"}
  ],
  "row_count": 1,
  "duration_ms": 28
}
```

---

### `GET /api/db/kv` & `POST /api/db/kv` & `DELETE /api/db/kv`
Namespaced document Key-Value store.

* **Set Key**:
```bash
curl -s -X POST https://itsjustayush-tab.fs.kg/api/db/kv \
  -H "Content-Type: application/json" \
  -d '{"collection": "desk_settings", "key": "light_color", "value": "#00FFCC"}'
```
* **Get Key**:
```bash
curl -s "https://itsjustayush-tab.fs.kg/api/db/kv?collection=desk_settings&key=light_color"
```
* **Get Entire Collection**:
```bash
curl -s "https://itsjustayush-tab.fs.kg/api/db/kv?collection=desk_settings"
```
* **Delete Key**:
```bash
curl -s -X DELETE "https://itsjustayush-tab.fs.kg/api/db/kv?collection=desk_settings&key=light_color"
```

---

## 7. Communication Bridge (LAN & Peripheral Gateway)

### `GET /api/bridge/sensors`
Returns detailed battery voltage, charging state, CPU thermal readings, load averages, and screen brightness.

```bash
curl -s https://itsjustayush-tab.fs.kg/api/bridge/sensors
```

---

### `GET /api/bridge/scan`
Inspects the tablet's local `/proc/net/arp` cache to detect active devices and the default gateway on `192.168.1.0/24`.

* **Response**:
```json
{
  "subnet": "192.168.1.0/24",
  "device_count": 4,
  "devices": [
    {"ip": "192.168.1.1", "mac": "c0:25:e9:xx:xx:xx", "hostname": "Default Gateway / Router", "status": "Active"},
    {"ip": "192.168.1.105", "mac": "70:85:c2:xx:xx:xx", "hostname": "Host / Device", "status": "Active"}
  ],
  "scanned_at": 1732115400
}
```

---

### `POST /api/bridge/ping`
Pings any local LAN device or external internet hostname from the tablet.

```bash
curl -s -X POST https://itsjustayush-tab.fs.kg/api/bridge/ping \
  -H "Content-Type: application/json" \
  -d '{"target": "192.168.1.1"}'
```

---

### `POST /api/bridge/wol`
Broadcasts a Wake-on-LAN magic packet to `192.168.1.255:9` to remotely power on desktop PCs.

```bash
curl -s -X POST https://itsjustayush-tab.fs.kg/api/bridge/wol \
  -H "Content-Type: application/json" \
  -d '{"mac": "D8:BB:C1:22:33:44"}'
```

---

### `POST /api/bridge/forward`
Acts as an out-of-band HTTP reverse proxy. Allows cloud agents to query private REST APIs or IoT devices situated inside your home LAN that have no external internet exposure.

```bash
curl -s -X POST https://itsjustayush-tab.fs.kg/api/bridge/forward \
  -H "Content-Type: application/json" \
  -d '{"url": "http://192.168.1.105:8000/status", "method": "GET"}'
```

---

## 8. Storage & File Vault APIs

The appliance enforces storage sandbox boundaries to `/storage/6328-1917` (30GB external MicroSD), `/sdcard`, and Termux home.

### `GET /api/files`
Browses directory trees on the 30GB external SD card.

```bash
curl -s "https://itsjustayush-tab.fs.kg/api/files?path=/storage/6328-1917"
```

---

### `GET /api/storage/index`
Fast recursive file indexer with keyword searching and file extension filtering.

* **Search all photos**:
```bash
curl -s "https://itsjustayush-tab.fs.kg/api/storage/index?path=/storage/6328-1917&ext=jpg"
```
* **Search audio recordings**:
```bash
curl -s "https://itsjustayush-tab.fs.kg/api/storage/index?path=/storage/6328-1917&ext=m4a"
```

---

### `GET /download`
Streams binary or text files from the tablet with `attachment` disposition headers.

```bash
curl -O "https://itsjustayush-tab.fs.kg/download?path=/storage/6328-1917/camera/snap_20261120_115039.jpg"
```

---

### `POST /api/upload`
Uploads files up to 250MB via multipart form data directly to the 30GB MicroSD card.

```bash
curl -X POST https://itsjustayush-tab.fs.kg/api/upload \
  -F "file=@./my_document.pdf" \
  -F "path=/storage/6328-1917/cloud_drop"
```

---

### `POST /api/storage/backup`
Triggers an automated compressed archive of databases, Termux configs, and system logs to `/storage/6328-1917/backups/`.

```bash
curl -s -X POST https://itsjustayush-tab.fs.kg/api/storage/backup
```

---

## 9. System Diagnostics & Logs

### `GET /api/system/logs`
Returns the last 50 lines of live server, supervisor watchdog, or Cloudflare tunnel logs.

* `type`: `"server"` (default), `"watchdog"`, `"cloudflared"`
```bash
curl -s "https://itsjustayush-tab.fs.kg/api/system/logs?type=watchdog"
```

---

## 10. Summary Cheat Sheet for AI Agents (Claude / Manus)

| Objective | Method | Path | Key Arguments |
| :--- | :--- | :--- | :--- |
| **Check Tablet Health** | `GET` | `/api/status` | None |
| **Capture Desk Photo** | `POST` | `/api/actuator/exec` | `{"tool":"take_photo","arguments":{"camera":"front"}}` |
| **Record Room Mic** | `POST` | `/api/actuator/exec` | `{"tool":"record_audio","arguments":{"duration_seconds":5}}` |
| **Speak Message** | `POST` | `/api/speak` | `{"text":"Message","mode":"neural"}` |
| **Change Face Theme** | `POST` | `/api/theme` | `{"theme":"nothing"}` or `{"theme":"flip"}` |
| **Telegram Status** | `GET` | `/api/telegram/status` | None |
| **Restart Telegram** | `POST` | `/api/telegram/restart` | None |
| **Wake Screen / Dim** | `POST` | `/api/actuator/exec` | `{"tool":"set_display_state","arguments":{"wake":true,"brightness":128}}` |
| **Scan Home Wi-Fi** | `GET` | `/api/bridge/scan` | None |
| **Run SQLite Query** | `POST` | `/api/db/sql` | `{"query":"SELECT * FROM ..."}` |
| **Ask Local Model** | `POST` | `/api/ai/chat` | `{"prompt":"Who is at the desk?"}` |
| **Download File** | `GET` | `/download` | `?path=/storage/6328-1917/...` |
| **Run Shell Command** | `POST` | `/api/exec` | `{"cmd":"free -m"}` |
