# MCP server

Each MCP client starts its own local stdio process. With the default KVM API
address, no arguments are needed:

```sh
autopaws-mcp
```

## Client configuration

For Claude Code:

```sh
claude mcp add --transport stdio --scope user autopaws -- \
  /absolute/path/to/autopaws-mcp
```

For Claude Desktop, add this to its MCP configuration:

```json
{
  "mcpServers": {
    "autopaws": {
      "command": "/absolute/path/to/autopaws-mcp"
    }
  }
}
```

On Windows, use absolute paths such as `C:\\Tools\\autopaws\\autopaws-mcp.exe` in
JSON. Add `-config /absolute/path/to/autopaws.yaml` to the client's arguments to
use the [shared configuration](configuration.md#configuration-file). Set
`token-file` or `token` there when authentication is enabled.
Restart the client after configuration changes. The API address is a JSON Lines
TCP service; see [local MCP client setup](https://modelcontextprotocol.io/docs/develop/connect-local-servers).

## Options and tools

MCP flags below use their names without the leading `-` in the
[shared configuration file](configuration.md#configuration-file); `config` is command-line only.
With no `-config`, MCP uses defaults and explicit flags only.

| Flag | Default | Meaning |
|---|---|---|
| `-config PATH` | off | Read the shared KVM/MCP YAML file |
| `-api host:port` | `127.0.0.1:9329` | KVM JSON Lines address, port 1–65535 |
| `-capture-log DIR` | off | Save unchanged JPEG screenshots; no retention limit |
| `-token-file PATH` | off | Read the API secret from a UTF-8 file |
| `-tesseract PATH` | automatic | Optional OCR engine; an invalid explicit path disables OCR |
| `-vision-api URL` | off | OpenAI-compatible base URL or full `chat/completions` endpoint for `wait_for` |
| `-vision-model NAME` | off | Model used to evaluate visual conditions; configure with `-vision-api` |
| `-vision-token-file PATH` | off | UTF-8 bearer-token file for the vision endpoint; separate from the KVM token |
| `-vision-max-width N` | `960` | Maximum width sent to vision, 64–4096; returned screenshots keep their original size |
| `-vision-request-json JSON` | `{"reasoning_effort":"none"}` | Provider options; may override sampling/output settings, but not `model`, `messages` or `stream` |

`vision-max-width` validation and default request options apply only when
vision is enabled.

| Tools | Purpose |
|---|---|
| `setup` | Guidance to confirm the target OS and choose its setup tool |
| `setup_windows`, `setup_linux`, `setup_macos` | Set session button defaults and return terminal/keyboard checklists |
| `setup_windows_displays`, `setup_macos_displays` | Platform display geometry checklists |
| `setup_linux_wayland`, `setup_linux_gnome_wayland`, `setup_linux_x11` | Linux display routing and geometry checklists |
| `setup_pointer` | Mapping, cursor-position, click and held-drag checklist |
| `type_text`, `send_key`, `send_key_sequence` | Keyboard actions |
| `list_keyboard_layouts`, `set_keyboard_layout` | Inspect or select target text maps |
| `mouse_move`, `mouse_click`, `mouse_drag`, `mouse_scroll` | Pointer actions |
| `get_mouse_mapping`, `set_mouse_mapping`, `reset_mouse_mapping` | Shared display geometry; configure before work when needed |
| `capture_screen` | Fresh JPEG image and native dimensions |
| `get_screen_text`, `execute_and_read`, `calibrate_keyboard` | Optional Tesseract OCR for screen text, command output and keyboard-map calibration |
| `get_device_info`, `list_capture_devices`, `set_capture_device`, `set_capture_resolution` | Device information and capture settings |

Text typing uses the KVM's `typing-delay-ms` setting; see
[configuration](configuration.md) for its CLI and YAML syntax.

## Coordinates and keyboard layouts

Call `setup` before controlling the target and after target, display or layout
changes. The user prepares capture as primary/main at the upper-left with a
supported native capture resolution, or mirrored. Capture first, then confirm
this from already-visible display settings or the user; do not navigate settings.
Otherwise stop before terminal keys. Confirm the **target** OS once from
desktop/settings evidence or the user; browser styling and the MCP host OS are
insufficient. Follow the selected checklist's
next-tool instruction:

- Windows: `setup_windows` → `setup_windows_displays` → `setup_pointer`.
- macOS: `setup_macos` → `setup_macos_displays` → `setup_pointer`.
- Linux: `setup_linux` reads the session type and desktop, then calls
  `setup_linux_x11` or `setup_linux_wayland`. The Wayland checklist routes GNOME
  to `setup_linux_gnome_wayland`; other desktops use already-visible settings or
  user-supplied geometry.
  All display checklists finish at `setup_pointer`.

GNOME uses target-side `busctl` and Python 3 to inspect native pixels and geometry.
It clears the terminal viewport and prints setup calls; copy their values unchanged.
Windows uses `EnumDisplaySettings` for physical pixel geometry, avoiding
DPI-virtualized screen bounds. Missing tools or a failed query stop setup.

Numbered steps provide concrete JSON calls, typed target queries and pointer
templates using observed values. With configured vision, launcher and command actions use
`wait_for`: require `condition_met` and inspect the returned image before
continuing. That image establishes coordinates without another capture. Pointer checks always use a fresh `capture_screen`. Without
vision, other actions also use input followed by `capture_screen`. A failed or
uncertain wait stops setup without replaying input. Vision checks readiness;
it does not verify exact keyboard-test text.

Each checklist moves forward or stops for clarification; children do not return
to parent checklists. OS checklists open a terminal only when needed, then
confirm it is on the captured display, visible, focused and at an empty prompt
before typing any probe or command. If it opens elsewhere, stop and ask the user
to move it.
With Tesseract available, call `calibrate_keyboard` with the empty input row
visible in the top half of the screen. Run the call by itself. It finds the changed input area itself;
the LLM supplies no bounding box.
Without it, ask the user for the active layout, type `aAqQyYzZ09 "'` and require
the user to confirm an exact match and clear it before any Enter. Wrong
launcher text stops the flow for the user to open/focus a terminal.
Display checklists inspect the target before comparing autopaws configuration.
`setup_pointer` requires a verified native-pixel match, using target queries or
output pixels from settings or the user. For verified mirroring with known
physical output pixels, setup first requests that capture resolution and verifies
a fresh frame. Unknown or still different sizes stop setup for the user to match
target output and capture resolution.
The KVM selects the capture mode;
output pixels and desktop mapping units are separate.
It then preserves correct mapping, applies needed corrections, and
requires two cursor-position checks separated on both axes before clicks and held-drag
verification. Application work starts only after these checks pass.
On a geometry failure, stop and ask the user to make capture primary/main at
the upper-left with the highest supported native capture resolution, or mirror.

The OS tools select relative button reports for Windows/Linux and absolute
reports for macOS for the calling MCP session. Explicit `button_mode` arguments
take precedence. Session defaults apply to positioned clicks and drags;
before OS setup, omitted modes use the daemon default. New
sessions need their own OS setup. Checklist tools send no target input
themselves and preserve valid screenshot coordinates, shared mapping/layout,
daemon/browser defaults and startup configuration. Inspection commands run on
the target through keyboard tools, not on the MCP host.
For macOS, move to the click point or drag start before positioned clicks/drags;
absolute button reports require coordinates, even after OS setup.

`get_device_info` and `list_keyboard_layouts` report configured autopaws text
maps, not a detected target OS or active OS keyboard layout. Use the observed
working window's input source to choose the map.

GNOME Wayland still spans the full extended desktop when capture is primary.
Inspect `get_mouse_mapping` and configure the
[display mapping](target-setup.md#display-mapping) before work when needed.
Before absolute movement, positioned clicks or drags, call `capture_screen`.
Coordinates are integer pixels in that session's latest screenshot, including
cropping. Pass them unchanged: the KVM applies display mapping. MCP mapping
replies omit the internal transform to avoid a second coordinate conversion.
In `set_mouse_mapping`, capture and span origins default to zero. Capture width
and height and span width and height are required.
Relative deltas are unscaled; clicks at the current pointer need no
screenshot. Mapping changes and capture-setting attempts invalidate screenshot coordinates; layout
changes preserve them. Cancelling a tool closes its API call and allows input
release cleanup. Use one operator; sessions do not merge held input.

Select a layout with `set_keyboard_layout({"layout":"se105"})` to match the
target's active input layout. Custom YAML names override built-ins; selecting
the same name reloads its file. Invalid selections keep the working map.
Restarting restores the startup layout. See
[layout selection](CREATING_LAYOUTS.md#changing-the-active-layout).

## OCR

OCR requires Tesseract, discovered at startup through
`-tesseract`, `PATH`, or Windows `ProgramFiles`/`ProgramFiles(x86)` installations.
Tesseract and vision are independently optional. Restart MCP after installing
Tesseract. Each Tesseract execution has a 15-second timeout. OCR does not set
screenshot coordinates. `execute_and_read` types a raw command
plus Enter, waits `wait_seconds` (default 1, range 0–60), then captures OCR output; the wait
does not establish command completion. Capture logs contain complete screenshots.

`calibrate_keyboard({"terminal":"posix"})` requires a visible, focused terminal
at an empty prompt in the screen's top half, ASCII input mode and readable text.
Use `terminal:"powershell"` for Windows PowerShell; `posix` for bash/zsh.
The server compares before/after images of the top half to find the changed
input line, then freezes that area for exact OCR and clear verification.
The LLM does not select coordinates. Ambiguous changes stop calibration.

Only built-in source maps are eligible; custom or overridden maps require
manual verification. The tool tries the current built-in map followed by other
built-ins, without Enter. Each candidate uses distinguishing characters needing
no Alt modifier or dead-key positions: letters/digits for German/French,
`@` for US/UK, and `:` for Japanese/Swedish. A match requires two fresh nonce
probes with exact text between `x` markers in Tesseract `eng` PSM 7 results;
text outside the markers is ignored. The OCR language is independent of the
target keyboard layout. Trailing spaces separate the cursor. Only a confidently isolated cursor rectangle is replaced
with the stored background in the private OCR copy; probe glyphs and original
captures remain unchanged. It clears with End then Ctrl+Home for PowerShell,
or End then Ctrl+U for POSIX, and verifies the row against its baseline using
PSM 6 before further input or success. There is no initial clear or Backspace.
Unreadable or failed checks attempt cleanup and restore the original map;
the result reports when clearing could not be verified. Without Tesseract,
setup requires user verification.

`get_screen_text` and `execute_and_read` accept `language`, defaulting to English
(`eng`) when omitted or empty. Use combinations such as `eng+swe` for English
and Swedish. The matching
Tesseract traineddata must be installed on the MCP host; missing models produce
an OCR error and are not installed automatically. This setting is independent of
the HID keyboard layout and target OS input source.

These two screen-text tools require `region: {x, y, width, height}`
in original captured screenshot pixels with a top-left origin. Choose the rectangle from
`capture_screen` and add padding around the text. For example, call
`get_screen_text` with:

```json
{"language": "eng+swe", "region": {"x": 100, "y": 180, "width": 300, "height": 80}}
```

Each call captures a fresh full frame, then crops before 2× OCR
preprocessing. Missing or null regions are rejected before capture or input.
Positions must be nonnegative and sizes positive. Invalid geometry, malformed language names and empty `+`
components are rejected before `execute_and_read` types. The rectangle must fit
the fresh capture; bounds and missing-model errors can occur after command input.
Results remain plain text and do not set mouse coordinates.

## Input with a visual condition

Configure an OpenAI-compatible vision service to enable `wait_for`. For example,
with a local service on port 11434 (use its actual URL and installed model name):

```sh
autopaws-mcp -api 127.0.0.1:9329 \
  -vision-api http://127.0.0.1:11434/v1 \
  -vision-model qwen3-vl-2b-instruct
```

For an authenticated service, add `-vision-token-file /path/to/vision.token`.
The client sends `Authorization: Bearer TOKEN`. When vision is enabled, omitted
`vision-request-json` sends `{"reasoning_effort":"none"}`. An explicit JSON object
replaces that default: use `'{}'` to omit `reasoning_effort` and let the provider
choose. Include `"reasoning_effort":"none"` when adding sampling or output options
to keep reasoning disabled. A service without JSON-schema support can override
`response_format` while MCP still validates the returned boolean object.
The service must return `{"satisfied": boolean}` in normal message content;
reasoning-only output is rejected.

With vision disabled, `wait_for` and `wait_timeout_ms` are absent from tool
schemas and rejected if supplied. When vision is configured, the seven
keyboard/mouse tools advertise these optional arguments:

```json
{
  "key": "enter",
  "wait_for": "A separate floating confirmation dialog with Continue and Cancel is visible over a dimmed page",
  "wait_timeout_ms": 15000
}
```

MCP validates the wait configuration before sending input. After successful
input it captures and checks candidate frames. After inference, it captures one
fresh screenshot within the remaining budget when a completed model result
exists. The returned image establishes the session's mouse coordinates.
`frame` describes that returned image; `predicate.frame` describes the earlier
original image whose resized copy the model evaluated. Each includes an ID,
SHA-256, dimensions and age since capture returned to MCP. The fresh screenshot
has not been evaluated by the helper. Matching frame IDs identify a fallback
to the checked image when no refresh is possible.

The observation budget includes capture, inference and the final refresh, starts after successful
input, defaults to 15000 ms and accepts 1–60000 ms. `wait_timeout_ms` requires a
nonblank `wait_for` prompt of at most 2048 bytes. The first fresh frame is always
checked; later candidates use a small pixel-change gate and recheck unchanged
content once 500 ms have elapsed since the previous completed inference. Capture and
inference stay sequential, with no queued screenshots.

`condition_met` reports the model's decision, not guaranteed task completion.
On `timeout`, `capture_error`, `analysis_error` or `invalid_output`,
`input.sent: true` preserves the successful input outcome: do not replay it
automatically. The last completed boolean result remains associated with
`predicate.frame`, even if a later check times out. An exhausted budget returns
the checked image without another capture. A failed refresh reports
`capture_error` with a detail and falls back to that image. No completed check
means `predicate.satisfied` is null and no image is returned. Capture-setting
changes invalidate the pending image and predicate and report `capture_changed`.
Cancellation stops the request without committing new screenshot coordinates.

Input and observation calls serialize within one MCP session. Other sessions,
the browser and direct API calls still require one operator. Screenshots and
conditions go to the configured vision service; `-capture-log` also logs wait
candidate screenshots. Without `wait_for`, tools return their input result
without capture or vision requests.

Checks sample individual frames, so a short-lived state between checks can be
missed. Prefer conditions that remain visible until the next action, and verify
the returned image before continuing.
