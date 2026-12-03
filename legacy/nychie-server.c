/*
 * NychieLab Ultra-Lightweight Micro-Server
 * Platform: Android ARM64 (Linux 4.4+)
 * Footprint: < 2 MB RAM, 0.0% Idle CPU
 * Author: Antigravity Systems Architect
 */

#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include <fcntl.h>
#include <dirent.h>
#include <sys/types.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/statvfs.h>
#include <netinet/in.h>
#include <arpa/inet.h>
#include <time.h>

#define PORT 8080
#define BUFFER_SIZE 65536

static const char *HTML_DASHBOARD =
"<!DOCTYPE html>\n"
"<html lang='en'>\n"
"<head>\n"
"<meta charset='UTF-8'>\n"
"<meta name='viewport' content='width=device-width, initial-scale=1.0'>\n"
"<title>NychieLab Server</title>\n"
"<style>\n"
"  :root { --bg: #090A0F; --card: #12151E; --border: #1E2333; --accent: #448AFF; --red: #D71920; --green: #00E676; --text: #E0E6ED; --sub: #8B949E; }\n"
"  * { box-sizing: border-box; margin: 0; padding: 0; font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, monospace; }\n"
"  body { background: var(--bg); color: var(--text); padding: 20px; max-width: 1000px; margin: 0 auto; }\n"
"  header { display: flex; justify-content: space-between; align-items: center; border-bottom: 1px solid var(--border); padding-bottom: 15px; margin-bottom: 20px; }\n"
"  .logo { font-size: 1.4rem; font-weight: 700; letter-spacing: 1px; display: flex; align-items: center; gap: 10px; }\n"
"  .badge { background: rgba(0,230,118,0.15); color: var(--green); padding: 4px 10px; border-radius: 12px; font-size: 0.75rem; font-weight: bold; }\n"
"  .grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(220px, 1fr)); gap: 16px; margin-bottom: 20px; }\n"
"  .card { background: var(--card); border: 1px solid var(--border); border-radius: 12px; padding: 18px; }\n"
"  .card h3 { font-size: 0.8rem; text-transform: uppercase; color: var(--sub); letter-spacing: 1px; margin-bottom: 8px; }\n"
"  .card .val { font-size: 1.8rem; font-weight: 700; color: #FFF; }\n"
"  .card .sub { font-size: 0.85rem; color: var(--sub); margin-top: 4px; }\n"
"  .bar-bg { width: 100%; height: 6px; background: rgba(255,255,255,0.08); border-radius: 3px; margin-top: 10px; overflow: hidden; }\n"
"  .bar-fill { height: 100%; background: var(--accent); border-radius: 3px; transition: width 0.3s; }\n"
"  .section-title { font-size: 1rem; color: #FFF; margin: 24px 0 12px; font-weight: 600; display: flex; align-items: center; gap: 8px; }\n"
"  .terminal { background: #050608; border: 1px solid var(--border); border-radius: 10px; overflow: hidden; }\n"
"  .term-header { background: #0E1118; padding: 8px 14px; font-size: 0.8rem; color: var(--sub); display: flex; justify-content: space-between; }\n"
"  .term-body { padding: 14px; min-height: 120px; max-height: 320px; overflow-y: auto; font-family: monospace; font-size: 0.85rem; white-space: pre-wrap; color: #81C784; }\n"
"  .term-input-box { display: flex; border-top: 1px solid var(--border); background: #0A0D14; }\n"
"  .term-input-box input { flex: 1; background: transparent; border: none; padding: 12px 14px; color: #FFF; font-family: monospace; font-size: 0.9rem; outline: none; }\n"
"  .term-input-box button { background: var(--accent); border: none; color: #FFF; padding: 0 20px; font-weight: 600; cursor: pointer; transition: opacity 0.2s; }\n"
"  .term-input-box button:hover { opacity: 0.9; }\n"
"  .actions { display: flex; flex-wrap: wrap; gap: 10px; margin-top: 15px; }\n"
"  .btn-act { background: #161B26; border: 1px solid var(--border); color: #FFF; padding: 10px 16px; border-radius: 8px; cursor: pointer; font-size: 0.85rem; font-weight: 500; transition: all 0.2s; }\n"
"  .btn-act:hover { background: #1F2636; border-color: var(--accent); }\n"
"</style>\n"
"</head>\n"
"<body>\n"
"<header>\n"
"  <div class='logo'><span>NYCHIE//OS</span> <span class='badge'>GLOBAL ONLINE</span></div>\n"
"  <div style='font-size:0.85rem; color:var(--sub);' id='uptime-text'>Lenovo Tab 7 Appliance</div>\n"
"</header>\n"
"<div class='grid'>\n"
"  <div class='card'>\n"
"    <h3>Battery Status</h3>\n"
"    <div class='val' id='batt-val'>--%</div>\n"
"    <div class='sub' id='batt-sub'>Status: Checking...</div>\n"
"    <div class='bar-bg'><div class='bar-fill' id='batt-bar' style='width: 0%'></div></div>\n"
"  </div>\n"
"  <div class='card'>\n"
"    <h3>Memory (RAM)</h3>\n"
"    <div class='val' id='ram-val'>-- MB</div>\n"
"    <div class='sub' id='ram-sub'>Available: -- MB</div>\n"
"    <div class='bar-bg'><div class='bar-fill' id='ram-bar' style='width: 0%'></div></div>\n"
"  </div>\n"
"  <div class='card'>\n"
"    <h3>Thermal & CPU</h3>\n"
"    <div class='val' id='temp-val'>-- &deg;C</div>\n"
"    <div class='sub' id='cpu-sub'>Load: --</div>\n"
"    <div class='bar-bg'><div class='bar-fill' id='temp-bar' style='width: 0%; background: #00E676;'></div></div>\n"
"  </div>\n"
"  <div class='card'>\n"
"    <h3>Internal Storage</h3>\n"
"    <div class='val' id='disk-val'>-- MB</div>\n"
"    <div class='sub' id='disk-sub'>Free of 3.2 GB</div>\n"
"    <div class='bar-bg'><div class='bar-fill' id='disk-bar' style='width: 0%'></div></div>\n"
"  </div>\n"
"</div>\n"
"<div class='section-title'>Remote Control & Scripts</div>\n"
"<div class='actions'>\n"
"  <button class='btn-act' onclick='runQuickCmd(\"uptime\")'>Server Uptime</button>\n"
"  <button class='btn-act' onclick='runQuickCmd(\"fastfetch --pipe false || neofetch --stdout\")'>System Neofetch</button>\n"
"  <button class='btn-act' onclick='runQuickCmd(\"free -m\")'>Memory Detail</button>\n"
"  <button class='btn-act' onclick='runQuickCmd(\"df -h\")'>Storage Detail</button>\n"
"  <button class='btn-act' onclick='sendTTS(\"NychieLab Server is online and operational\")'>Speak Text (TTS)</button>\n"
"  <button class='btn-act' onclick='runQuickCmd(\"input keyevent KEYCODE_WAKEUP\")'>Wake Tablet Screen</button>\n"
"</div>\n"
"<div class='section-title'>Live Linux Terminal</div>\n"
"<div class='terminal'>\n"
"  <div class='term-header'><span>aarch64 Linux 4.4 // Bash</span><span id='exec-status'>Ready</span></div>\n"
"  <div class='term-body' id='term-out'>NychieLab Global Shell initialized.\nEnter command above or choose quick action.</div>\n"
"  <div class='term-input-box'>\n"
"    <input type='text' id='cmd-input' placeholder='Type command (e.g. uname -a, ps, ls -la /sdcard)...' onkeydown='if(event.key===\"Enter\") execCmd()'>\n"
"    <button onclick='execCmd()'>Execute</button>\n"
"  </div>\n"
"</div>\n"
"<script>\n"
"  async function refreshStats() {\n"
"    try {\n"
"      const res = await fetch('/api/status');\n"
"      const d = await res.json();\n"
"      document.getElementById('batt-val').innerText = d.battery_pct + '%';\n"
"      document.getElementById('batt-sub').innerText = 'Status: ' + d.battery_status + ' (' + (d.battery_temp/10).toFixed(1) + '°C)';\n"
"      document.getElementById('batt-bar').style.width = d.battery_pct + '%';\n"
"      document.getElementById('ram-val').innerText = d.ram_used_mb + ' MB';\n"
"      document.getElementById('ram-sub').innerText = 'Available: ' + d.ram_avail_mb + ' / ' + d.ram_total_mb + ' MB';\n"
"      document.getElementById('ram-bar').style.width = Math.round((d.ram_used_mb / d.ram_total_mb)*100) + '%';\n"
"      document.getElementById('temp-val').innerText = (d.battery_temp / 10).toFixed(1) + ' °C';\n"
"      document.getElementById('cpu-sub').innerText = 'Load: ' + d.load_avg;\n"
"      document.getElementById('disk-val').innerText = d.disk_free_mb + ' MB';\n"
"      document.getElementById('disk-sub').innerText = 'Free of ' + d.disk_total_mb + ' MB';\n"
"      document.getElementById('uptime-text').innerText = 'Uptime: ' + d.uptime;\n"
"    } catch(e) {}\n"
"  }\n"
"  async function execCmd() {\n"
"    const inp = document.getElementById('cmd-input');\n"
"    const cmd = inp.value.trim();\n"
"    if (!cmd) return;\n"
"    inp.value = '';\n"
"    const out = document.getElementById('term-out');\n"
"    document.getElementById('exec-status').innerText = 'Executing...';\n"
"    out.innerText += '\\n$ ' + cmd + '\\n';\n"
"    out.scrollTop = out.scrollHeight;\n"
"    try {\n"
"      const res = await fetch('/api/exec', { method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify({cmd}) });\n"
"      const d = await res.json();\n"
"      out.innerText += d.output;\n"
"    } catch(e) { out.innerText += 'Error executing command: ' + e; }\n"
"    document.getElementById('exec-status').innerText = 'Ready';\n"
"    out.scrollTop = out.scrollHeight;\n"
"  }\n"
"  function runQuickCmd(cmd) {\n"
"    document.getElementById('cmd-input').value = cmd;\n"
"    execCmd();\n"
"  }\n"
"  async function sendTTS(text) {\n"
"    const msg = prompt('Enter message to speak on tablet speaker:', text);\n"
"    if (!msg) return;\n"
"    runQuickCmd('termux-tts-speak \"' + msg.replace(/\"/g, '\\\\\"') + '\" || echo \"[TTS]: ' + msg + '\"');\n"
"  }\n"
"  refreshStats();\n"
"  setInterval(refreshStats, 3000);\n"
"</script>\n"
"</body>\n"
"</html>\n";

static void get_system_status(char *json_out, size_t max_len) {
    int batt_pct = 100;
    char batt_status[32] = "Discharging";
    int batt_temp = 290;
    long ram_total = 966, ram_avail = 500, ram_free = 50;
    char load_avg[64] = "0.10 0.15 0.20";
    char uptime_str[64] = "Unknown";
    long disk_free = 500, disk_total = 3200;

    FILE *f = fopen("/sys/class/power_supply/battery/capacity", "r");
    if (f) { fscanf(f, "%d", &batt_pct); fclose(f); }

    f = fopen("/sys/class/power_supply/battery/status", "r");
    if (f) { fscanf(f, "%31s", batt_status); fclose(f); }

    f = fopen("/sys/class/power_supply/battery/temp", "r");
    if (f) { fscanf(f, "%d", &batt_temp); fclose(f); }

    f = fopen("/proc/meminfo", "r");
    if (f) {
        char line[128];
        while (fgets(line, sizeof(line), f)) {
            if (strncmp(line, "MemTotal:", 9) == 0) sscanf(line + 9, "%ld", &ram_total);
            else if (strncmp(line, "MemFree:", 8) == 0) sscanf(line + 8, "%ld", &ram_free);
            else if (strncmp(line, "MemAvailable:", 13) == 0) sscanf(line + 13, "%ld", &ram_avail);
        }
        fclose(f);
        ram_total /= 1024;
        ram_avail /= 1024;
        ram_free /= 1024;
    }

    f = fopen("/proc/loadavg", "r");
    if (f) {
        fgets(load_avg, sizeof(load_avg), f);
        char *nl = strchr(load_avg, '\n');
        if (nl) *nl = '\0';
        fclose(f);
    }

    f = fopen("/proc/uptime", "r");
    if (f) {
        double up_secs = 0;
        if (fscanf(f, "%lf", &up_secs) == 1) {
            int d = (int)(up_secs / 86400);
            int h = (int)((up_secs - d * 86400) / 3600);
            int m = (int)((up_secs - d * 86400 - h * 3600) / 60);
            snprintf(uptime_str, sizeof(uptime_str), "%dd %dh %dm", d, h, m);
        }
        fclose(f);
    }

    struct statvfs st;
    if (statvfs("/data", &st) == 0) {
        disk_free = (st.f_bavail * st.f_frsize) / (1024 * 1024);
        disk_total = (st.f_blocks * st.f_frsize) / (1024 * 1024);
    }

    long ram_used = ram_total - ram_avail;
    if (ram_used < 0) ram_used = ram_total - ram_free;

    snprintf(json_out, max_len,
        "{\n"
        "  \"battery_pct\": %d,\n"
        "  \"battery_status\": \"%s\",\n"
        "  \"battery_temp\": %d,\n"
        "  \"ram_total_mb\": %ld,\n"
        "  \"ram_avail_mb\": %ld,\n"
        "  \"ram_used_mb\": %ld,\n"
        "  \"load_avg\": \"%s\",\n"
        "  \"uptime\": \"%s\",\n"
        "  \"disk_free_mb\": %ld,\n"
        "  \"disk_total_mb\": %ld\n"
        "}",
        batt_pct, batt_status, batt_temp,
        ram_total, ram_avail, ram_used,
        load_avg, uptime_str,
        disk_free, disk_total
    );
}

static void execute_shell_command(const char *cmd, char *out_buf, size_t max_out) {
    out_buf[0] = '\0';
    char full_cmd[1024];
    snprintf(full_cmd, sizeof(full_cmd), "export PATH=/data/data/com.termux/files/usr/bin:/system/bin:$PATH; %s", cmd);
    FILE *fp = popen(full_cmd, "r");
    if (!fp) {
        snprintf(out_buf, max_out, "Failed to fork shell process.\n");
        return;
    }
    size_t total = 0;
    char chunk[512];
    while (fgets(chunk, sizeof(chunk), fp) && total < max_out - 1) {
        size_t len = strlen(chunk);
        if (total + len < max_out - 1) {
            strcat(out_buf, chunk);
            total += len;
        } else break;
    }
    pclose(fp);
}

int main() {
    int server_fd, client_fd;
    struct sockaddr_in address;
    int opt = 1;
    socklen_t addrlen = sizeof(address);
    char *buffer = malloc(BUFFER_SIZE);

    if ((server_fd = socket(AF_INET, SOCK_STREAM, 0)) == 0) {
        perror("socket failed");
        return 1;
    }

    setsockopt(server_fd, SOL_SOCKET, SO_REUSEADDR, &opt, sizeof(opt));

    address.sin_family = AF_INET;
    address.sin_addr.s_addr = INADDR_ANY;
    address.sin_port = htons(PORT);

    if (bind(server_fd, (struct sockaddr *)&address, sizeof(address)) < 0) {
        perror("bind failed");
        return 1;
    }

    if (listen(server_fd, 10) < 0) {
        perror("listen failed");
        return 1;
    }

    printf("[NychieLab Server] Listening on http://0.0.0.0:%d\n", PORT);
    fflush(stdout);

    while (1) {
        client_fd = accept(server_fd, (struct sockaddr *)&address, &addrlen);
        if (client_fd < 0) continue;

        memset(buffer, 0, BUFFER_SIZE);
        ssize_t bytes_read = read(client_fd, buffer, BUFFER_SIZE - 1);
        if (bytes_read <= 0) {
            close(client_fd);
            continue;
        }

        if (strncmp(buffer, "GET / ", 6) == 0 || strncmp(buffer, "GET /index.html", 15) == 0) {
            char header[256];
            snprintf(header, sizeof(header),
                "HTTP/1.1 200 OK\r\nContent-Type: text/html; charset=utf-8\r\nContent-Length: %zu\r\nConnection: close\r\n\r\n",
                strlen(HTML_DASHBOARD));
            write(client_fd, header, strlen(header));
            write(client_fd, HTML_DASHBOARD, strlen(HTML_DASHBOARD));
        } else if (strncmp(buffer, "GET /api/status", 15) == 0) {
            char status_json[1024];
            get_system_status(status_json, sizeof(status_json));
            char header[256];
            snprintf(header, sizeof(header),
                "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nAccess-Control-Allow-Origin: *\r\nContent-Length: %zu\r\nConnection: close\r\n\r\n",
                strlen(status_json));
            write(client_fd, header, strlen(header));
            write(client_fd, status_json, strlen(status_json));
        } else if (strncmp(buffer, "POST /api/exec", 14) == 0) {
            char *body = strstr(buffer, "\r\n\r\n");
            if (body && strlen(body + 4) == 0) {
                // Read the rest of the body if not in first packet
                ssize_t more = read(client_fd, buffer + bytes_read, BUFFER_SIZE - 1 - bytes_read);
                if (more > 0) {
                    bytes_read += more;
                    buffer[bytes_read] = '\0';
                    body = strstr(buffer, "\r\n\r\n");
                }
            }

            char cmd_extracted[512] = "";
            char *search_ptr = body ? body + 4 : buffer;
            char *cmd_key = strstr(search_ptr, "cmd");
            if (cmd_key) {
                char *colon = strchr(cmd_key, ':');
                if (colon) {
                    char *start = strchr(colon, '"');
                    if (start) {
                        start++;
                        char *end = strchr(start, '"');
                        if (end) {
                            size_t cmd_len = end - start;
                            if (cmd_len < sizeof(cmd_extracted)) {
                                strncpy(cmd_extracted, start, cmd_len);
                                cmd_extracted[cmd_len] = '\0';
                            }
                        }
                    }
                }
            }

            char exec_output[16384] = "";
            if (strlen(cmd_extracted) > 0) {
                execute_shell_command(cmd_extracted, exec_output, sizeof(exec_output) - 512);
            } else {
                snprintf(exec_output, sizeof(exec_output), "No valid command payload provided.");
            }

            // Simple JSON escaping for quotes and newlines
            char json_resp[20480];
            strcpy(json_resp, "{\"output\": \"");
            size_t j_idx = strlen(json_resp);
            for (size_t i = 0; exec_output[i] != '\0' && j_idx < sizeof(json_resp) - 30; i++) {
                if (exec_output[i] == '"') {
                    json_resp[j_idx++] = '\\'; json_resp[j_idx++] = '"';
                } else if (exec_output[i] == '\\') {
                    json_resp[j_idx++] = '\\'; json_resp[j_idx++] = '\\';
                } else if (exec_output[i] == '\n') {
                    json_resp[j_idx++] = '\\'; json_resp[j_idx++] = 'n';
                } else if (exec_output[i] == '\r') {
                    // skip
                } else {
                    json_resp[j_idx++] = exec_output[i];
                }
            }
            json_resp[j_idx] = '\0';
            strcat(json_resp, "\"}");

            char header[256];
            snprintf(header, sizeof(header),
                "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nAccess-Control-Allow-Origin: *\r\nContent-Length: %zu\r\nConnection: close\r\n\r\n",
                strlen(json_resp));
            write(client_fd, header, strlen(header));
            write(client_fd, json_resp, strlen(json_resp));
        } else {
            const char *not_found = "HTTP/1.1 404 Not Found\r\nContent-Length: 9\r\nConnection: close\r\n\r\nNot Found";
            write(client_fd, not_found, strlen(not_found));
        }

        close(client_fd);
    }

    free(buffer);
    close(server_fd);
    return 0;
}
