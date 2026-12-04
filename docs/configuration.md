# Configuration

The daemon uses defaults unless you supply flags or a YAML file.

```sh
autopaws-kvm --help
autopaws-kvm --version
```

The viewer listens on `127.0.0.1:9330` by default. Use `-web host:port` or
`-web=host:port` to choose an address. Bare `-web` keeps the configured value,
including `web: ""`. Use `-noweb` or `-web=` to disable the viewer, including
when a configuration file enables it. The daemon rejects `-web` and `-noweb`
together.
For a viewer without the API, add `-api ''`. At least one listener must be enabled.
Use `--version` and `--list-devices` separately from daemon flags.

## Configuration file

Precedence is defaults, an explicitly selected YAML file, then explicit flags.
There are no environment overrides, automatic file searches or live reloads:

```sh
autopaws-kvm -config ./autopaws.yaml -web-fps 30
autopaws-mcp -config ./autopaws.yaml
```

See [the example configuration](../examples/autopaws.yaml). YAML settings use the
same names as their flags; `token` is YAML-only. `config`, `version`, `list-devices`
and `noweb` are command-line only. Both binaries accept the same file, sharing
`api`, `token` and `token-file`.
Each uses its own remaining settings; see [MCP options](mcp.md#options-and-tools)
for client-specific settings. Relative file paths resolve from the
process's working directory. Explicit false, empty and zero values override the
file. Use `=false` for boolean flags, such as `-autocrop=false`. YAML must be one
scalar-valued mapping; unknown/duplicate keys, nulls, aliases and extra documents
are rejected.

Use a connectable `api` address for MCP. If KVM binds a wildcard address or runs
on another host, override it for MCP, for example
`autopaws-mcp -config ./autopaws.yaml -api kvm-host:9329`.

| Setting | Default | Meaning |
|---|---|---|
| `api` | `127.0.0.1:9329` | JSON Lines API `host:port`; empty disables it |
| `web` | `127.0.0.1:9330` | Viewer `host:port`; empty disables it |
| `token` | empty | Inline shared secret for API, web and MCP; alternative to `token-file` |
| `token-file` | empty | Read the shared secret from a UTF-8 file instead |
| `serial-device` | empty | Serial path or Windows `COMn`; empty auto-detects CH340/CH341 |
| `serial-baud` | `9600` | Supported baud rate below |
| `screen-width` | `0` | Target coordinate width; zero follows negotiated capture width |
| `screen-height` | `0` | Target coordinate height; zero follows negotiated capture height |
| `target-layout` | `us104` | Target text layout |
| `typing-delay-ms` | `0` | Pause after each `type_text` character or key tag, in integer milliseconds, 0–60000 |
| `layouts-dir` | empty | Custom layouts, searched before built-ins |
| `mouse-button-mode` | `relative` | `relative` or `absolute` button reports |
| `mouse-absolute-refresh` | `false` | Opt in to refreshing absolute positions before input; see [mouse compatibility](target-setup.md#mouse-compatibility) |
| `mouse-mode` | `legacy` | Identity mapping, or `extended` to require display geometry before positioned input |
| `capture-device` | empty | Linux video path, macOS `avfoundation:NAME` or Windows `dshow:NAME`; empty auto-selects |
| `capture-width` | `0` | Zero with capture-height selects the highest advertised capture resolution; otherwise explicit width |
| `capture-height` | `0` | Zero with capture-width selects automatic capture; otherwise explicit height |
| `autocrop` | `false` | Crop verified bars using the target aspect; applies only with both screen dimensions explicitly positive |
| `web-fps` | `20` | Viewer frame rate, 1–120 |
| `audio-device` | empty | Linux PCM path, macOS `avfoundation:NAME` or Windows `dshow:NAME`; `off` disables audio |
| `log-level` | `info` | `debug`, `info`, `warn` or `error` |
| `debug-keys` | `false` | Log input/packet records regardless of log level |

Supported baud rates: 1200, 1800, 2400, 4800, 9600, 19200, 38400, 57600 and 115200.

`typing-delay-ms` applies to automated `type_text` input through API and MCP,
including the last character or tag. Set it in the KVM configuration or with
`-typing-delay-ms N`; restart the KVM to change it.
Serial transport paces key press/release reports.

Screen dimensions define the API's coordinate grid. Each omitted or zero axis
follows the actual negotiated, uncropped capture size; a positive override fixes
only that axis. Capture dimensions must both be zero (automatic) or both positive (an explicit
request, each at most 4294967295). Automatic capture selects the highest advertised
resolution by pixel area. This is the USB capture mode, not detection of incoming
HDMI timing; match the target output to it for 1:1 pixels. The device can negotiate
another size, so inspect the actual format and fresh image dimensions.
At the same resolution, supported uncompressed input with a known color
interpretation is preferred over MJPEG where the backend exposes that choice. Frame rate does not take priority over
image detail. Screenshots and the viewer share the preserved image; see
[capture formats](browser.md).

Unknown automatic axes report zero in `get_device_info` and block positioned
input until capture delivers a frame. Call `capture_frame` or open the viewer
to start capture. Keyboard, relative movement and position-free button actions
remain available. A one-pixel coordinate axis maps to HID zero. See
[keyboard layouts](CREATING_LAYOUTS.md) for built-in and custom text maps.

Listen addresses accept hostnames, IPv4 and bracketed IPv6. An empty host binds
all interfaces; ports are 0–65535, with zero selecting an ephemeral port.
Logs go to stderr. SIGINT/SIGTERM stop the daemon and attempt input release;
use Ctrl+C in a Windows console. Kernel device calls can outlast application cleanup deadlines.

## Troubleshooting device selection

Use device discovery when automatic selection fails, chooses the wrong device,
or you need capture formats (Linux) or an explicit audio selector:

```sh
autopaws-kvm --list-devices
```

`--list-devices` marks automatic defaults with `*`. It probes video formats on
Linux without starting a stream or opening serial/audio devices. Multiple serial
adapters require `-serial-device`. Prefer stable `/dev/serial/by-id` or
`/dev/serial/by-path` paths over `ttyUSBn`.
