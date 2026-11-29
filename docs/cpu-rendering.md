# CPU rendering foundation

R05 extends the existing native Go FFmpeg renderer. It supports trimming, H.264/AAC MP4 transcoding, scale and letterbox aspect-ratio adjustment, normalized concatenation, background audio replacement or mixing, subtitles, and an image/logo overlay. It also renders a single still image for an explicit duration. This is the rendering primitive; durable tasks, workspace render actions and distributed transfer are later roadmap items.

The existing `kubereel render --input PATH --output PATH` command reads a strict JSON request through the configured artifact store. Relative input keys resolve in that store; remote URLs and arbitrary FFmpeg arguments are rejected. The same renderer remains available to existing local rendering fixtures. Source assets uploaded through R04 have backend-generated keys; users do not need to configure worker filesystem paths in the eventual workspace.

```json
{
  "operation": "render_mp4",
  "inputs": ["clips/source.mp4"],
  "startSeconds": 1,
  "durationSeconds": 4,
  "width": 1280,
  "height": 720,
  "fps": 24,
  "preset": "balanced",
  "audioInput": "audio/music.wav",
  "audioMode": "mix",
  "audioVolume": 0.3,
  "loopAudio": true,
  "subtitleInput": "subtitles/words.srt",
  "overlay": {"input": "images/logo.png", "x": 32, "y": 32, "width": 96, "height": 96}
}
```

Supported operation names remain merge, trim, resize, aspect_ratio, add_audio, normalize and render_mp4. New composition settings can accompany compatible operations; external audio is allowed for add_audio and render_mp4. A single PNG/JPEG/WebP primary image is accepted only for render_mp4 with a positive explicit duration and no trim offset. A still cannot be mixed with video inputs in one request; render it first before concatenation.

## Output and composition rules

| Setting | Behavior |
| --- | --- |
| preset omitted or fast | libx264 veryfast, CRF 23 |
| preset balanced | libx264 medium, CRF 23 |
| preset quality | libx264 slow, CRF 18 |
| audioMode omitted or replace | Replace source audio with audioInput |
| audioMode mix | Preserve source audio and mix the background; every visual input must contain audio |
| audioVolume | Background amplitude 0–2, default 1; zero mutes it |
| loopAudio | Repeat background music; default false pads a shorter track with silence |
| subtitleInput | Burn UTF-8 SRT, ASS or WebVTT events into the resulting video |
| overlay | One PNG/JPEG/WebP rectangle; even size 16–3840, nonnegative position wholly within output |

Mixing uses a bounded limiter to reduce clipping; it is not a loudness-normalization pass. Source audio is preserved without an external track when every video input contains audio. Mixing a silent input produces an explicit error. Concatenation without a replacement track omits audio when any input lacks audio, matching the existing contract. Preparing explicit silence for such clips is outside this primitive.

Trimming seeks the visual input. Background music and subtitle timestamps start at zero on the rendered scene timeline. An overlay preserves source transparency, scales to the configured rectangle and repeats the image for the full scene. Subtitles render above the overlay. Custom filter expressions, arbitrary encoder parameters, external fonts and remote resources are not accepted.

Video durations are derived from probed inputs and bounded by an explicit requested duration when shorter. A trim starting after the source is rejected. Finite output `-t` prevents padded/looped background audio from extending or indefinitely blocking rendering. Output duration is checked within frame/muxing tolerance, alongside H.264 video, AAC when expected, dimensions and an explicitly requested FPS. CPU presets never change silently.

## Execution bounds

Inputs are staged into a private temporary directory with streamed copies, context cancellation and a 1 GiB limit per ordinary input. Up to 32 video inputs are allowed. Overlay bytes are capped at 32 MiB; subtitles at 2 MiB. FFprobe uses the explicit single-file demuxer, bounded metadata and existing 30-second probe deadline. FFmpeg receives generated paths and typed arguments through exec.CommandContext without a shell. Image inputs use a fixed codec and non-pattern single-file image demuxer. Output and diagnostic buffers are bounded.

Subtitle conversion pins its format and writes a bounded local ASS file. The ASS filter reads only the fixed captions.ass name from its scratch directory. Uploaded names and text do not become filter syntax. The container includes DejaVu fonts so subtitle behavior does not depend on host font installation. User media can still contain malicious decoder data; non-root execution and Kubernetes resource/isolation limits remain necessary.

FFmpeg uses one decoder/filter thread and two encoder threads by default. Rendering has a two-hour context deadline and a 1 GiB output cap. A failed render never publishes its output. Scratch directories are removed after success, failure and cancellation. R06 adds an immutable runner envelope and aggregate scratch/input budgets; R10 adds Kubernetes limits. GPU encoding and stream-copy export optimization remain R14 and R19 respectively.

The implementation uses FFmpeg's documented [amix](https://ffmpeg.org/ffmpeg-filters.html#amix), [overlay](https://ffmpeg.org/ffmpeg-filters.html#overlay-1), [ASS/subtitle filters](https://ffmpeg.org/ffmpeg-filters.html#ass), and [libx264 options](https://ffmpeg.org/ffmpeg-codecs.html#libx264_002c-libx264rgb). Real-media tests inspect rendered pixels, spectral components of audio and durations in addition to probing output streams.
