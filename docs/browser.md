# Capture and browser viewer

Linux capture uses V4L2, preferring uncompressed formats at the selected resolution
with MJPEG as a fallback. Automatic video selection prefers non-webcam names;
automatic audio matches the selected video's USB device. An explicit PCM path
stays fixed. macOS uses FFmpeg/AVFoundation; Windows uses FFmpeg/DirectShow.
Both require explicit audio selection and use separate FFmpeg video/audio processes.

Capture preserves native image dimensions and delivers high-quality JPEG to the
viewer and snapshots. Linux MJPEG input passes through without recompression; raw
frames and cropped snapshots are JPEG-encoded. Image quality also depends on the
target output and capture source.
FFmpeg encodes 4:4:4 JPEG; Go encodes raw Linux frames and cropped snapshots at
quality 98 with 4:2:0 chroma subsampling.

Cropping is disabled by default, preserving the full capture frame.

Optional `-autocrop` applies only when both `screen-width` and `screen-height`
are explicitly positive. It uses their aspect ratio to find the centered target
area, then verifies the surrounding bars are black. Either automatic axis keeps
the full frame; capture size alone does not identify target content. Explicit
dimensions must match the target's output aspect. Dark content within that area
does not change the crop. Keep cropping disabled without centered,
aspect-preserving scaling. Bars too narrow to verify remain visible.

Capture starts on demand and stops after ten seconds without video demand.
Snapshots wait up to five seconds for a fresh decodable frame and optionally crop
validated black bars. Linux timestamps reflect device capture; macOS/Windows
timing estimates pipe receipt and cannot account for FFmpeg/OS buffering. A fresh frame does not
prove the target finished processing input. Missing capture hardware leaves
keyboard, relative movement and position-free button actions usable. Positioned
API input needs both effective target dimensions. Device/resolution changes
invalidate pending snapshots with `capture changed`.

For display geometry, see [target setup](target-setup.md#display-mapping).

The viewer opens in View only mode. Turn it off and click the video to focus
physical keyboard and mouse input, independent of the text layout.
The toolbar offers Ctrl+Alt+Delete, Alt+Tab, view-only mode, cursor,
sizing and fullscreen controls. Turn on **macOS mouse** for a macOS target to
send absolute button reports. Turn it off to send relative button reports.
The viewer starts with the daemon's configured button mode and keeps your
choice across reconnects in the same page. Focus loss, view-only mode and stream
changes release held input. Connections reconnect automatically without replaying input.
Keyboard Lock depends on browser support; toolbar shortcuts remain available.
The installable viewer caches no assets or media.
Fit caps the image at one capture pixel per display pixel and downsizes as needed.
The **1:1** control uses one capture pixel per display pixel, accounting for browser
zoom and display pixel density; scroll to inspect areas outside the viewport.
The viewer drops superseded frames to maintain frame rate.

## Browser audio

Click Audio to play and mute to stop. Playback requires AudioWorklet and a secure
context; use localhost or an [SSH tunnel](security.md). Errors leave video and input
usable. macOS and Windows convert audio to 48 kHz stereo; Linux uses the negotiated PCM rate.
Audio choices persist across reconnects. Recovery flushes buffered samples;
configuration changes reopen the selected source. The server/browser application
queues total at most 200 ms, excluding capture, network and output-device latency.
See [ALSA setup](../alsa/README.md).

For wire formats and input rules, see the [API reference](../api/PROTOCOL.md) and
[browser protocol](../web/PROTOCOL.md). Go clients can use `apiclient`.
