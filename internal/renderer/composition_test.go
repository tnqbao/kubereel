package renderer

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"github.com/tnqbao/kubereel/internal/storage"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestCompositionValidation(t *testing.T) {
	volume := math.NaN()
	cases := []Request{
		{Operation: OpRenderMP4, Inputs: []string{"still.png"}},
		{Operation: OpRenderMP4, Inputs: []string{"still.png", "b.mp4"}, DurationSeconds: 1},
		{Operation: OpRenderMP4, Inputs: []string{"a.mp4"}, Preset: "-y"},
		{Operation: OpRenderMP4, Inputs: []string{"a.mp4"}, AudioMode: "mix"},
		{Operation: OpRenderMP4, Inputs: []string{"a.mp4"}, AudioInput: "b.wav", AudioVolume: &volume},
		{Operation: OpRenderMP4, Inputs: []string{"a.mp4"}, SubtitleInput: "../escape.srt"},
		{Operation: OpRenderMP4, Inputs: []string{"a.mp4"}, SubtitleInput: "https://example.com/a.srt"},
		{Operation: OpRenderMP4, Inputs: []string{"a.mp4"}, Overlay: &ImageOverlay{Input: "logo.svg", Width: 16, Height: 16}},
		{Operation: OpRenderMP4, Inputs: []string{"a.mp4"}, Overlay: &ImageOverlay{Input: "logo.png", X: -1, Width: 16, Height: 16}},
	}
	for _, req := range cases {
		if err := ValidateRequest(req); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("accepted invalid request %+v: %v", req, err)
		}
	}
	for _, name := range []string{"fast", "balanced", "quality"} {
		if err := ValidateRequest(Request{Operation: OpRenderMP4, Inputs: []string{"still.png"}, DurationSeconds: 1, Preset: name}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRealCompositionPixelsAudioAndDuration(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is required")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	root := t.TempDir()
	store, err := storage.NewFilesystem(root, 64<<20, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	dir := t.TempDir()
	// Two distinct tones make replacement, mixing, and looping observable.
	clip := filepath.Join(dir, "source.mp4")
	runFFmpegTestHelper(t, "-f", "lavfi", "-i", "color=black:s=320x240:r=24:d=1.5", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=44100:duration=1.5", "-threads", "1", "-c:v", "libx264", "-c:a", "aac", "-shortest", clip)
	putFileIntoStore(t, store, "source.mp4", clip)
	music := filepath.Join(dir, "music.wav")
	runFFmpegTestHelper(t, "-f", "lavfi", "-i", "sine=frequency=880:sample_rate=44100:duration=0.3", music)
	putFileIntoStore(t, store, "music.wav", music)
	var logo bytes.Buffer
	red := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			red.Set(x, y, color.RGBA{R: 255, A: 255})
		}
	}
	if err := png.Encode(&logo, red); err != nil {
		t.Fatal(err)
	}
	if err := store.Put(ctx, "logo.png", bytes.NewReader(logo.Bytes())); err != nil {
		t.Fatal(err)
	}
	if err := store.Put(ctx, "words.srt", bytes.NewBufferString("1\n00:00:00,000 --> 00:00:01,500\nKubeReel\n")); err != nil {
		t.Fatal(err)
	}
	renderer := New()
	for _, mode := range []string{"replace", "mix"} {
		t.Run(mode, func(t *testing.T) {
			req := Request{Operation: OpRenderMP4, Inputs: []string{"source.mp4"}, FPS: 24, AudioInput: "music.wav", AudioMode: mode, LoopAudio: true, SubtitleInput: "words.srt", Overlay: &ImageOverlay{Input: "logo.png", X: 16, Y: 16, Width: 32, Height: 32}}
			output := "out-" + mode + ".mp4"
			if err := renderer.Render(ctx, store, req, output); err != nil {
				t.Fatal(err)
			}
			filename := filepath.Join(root, output)
			info, err := renderer.InspectFile(ctx, filename, "mov")
			if err != nil || math.Abs(info.DurationSeconds-1.5) > 0.1 {
				t.Fatalf("duration=%+v error=%v", info, err)
			}
			pixels := decodeFixture(t, ctx, filename, "-ss", "0.7", "-frames:v", "1", "-an", "-threads", "1", "-f", "rawvideo", "-pix_fmt", "rgb24")
			if len(pixels) != 320*240*3 {
				t.Fatalf("decoded pixel count %d", len(pixels))
			}
			at := 3 * (25*320 + 25)
			if pixels[at] < 180 || pixels[at+1] > 50 {
				t.Fatal("red logo did not appear inside the configured rectangle")
			}
			at = 3 * (25*320 + 100)
			if pixels[at] > 30 {
				t.Fatal("logo was drawn outside the configured rectangle")
			}
			lit := 0
			for y := 160; y < 240; y++ {
				for x := 0; x < 320; x++ {
					if pixels[3*(y*320+x)] > 180 {
						lit++
					}
				}
			}
			if lit < 10 {
				t.Fatal("subtitle text is absent from the rendered frame")
			}
			pcm := decodeFixture(t, ctx, filename, "-ss", "0.6", "-t", "0.2", "-vn", "-ac", "1", "-ar", "44100", "-f", "s16le")
			a, b := toneAmplitude(pcm, 440), toneAmplitude(pcm, 880)
			if b < 0.02 {
				t.Fatalf("looped background tone missing at 0.6 seconds: %f", b)
			}
			if mode == "mix" && a < 0.02 {
				t.Fatalf("original audio was replaced: %f", a)
			}
			if mode == "replace" && a > 0.01 {
				t.Fatalf("original audio leaked into replacement: %f", a)
			}
		})
	}
	for _, ext := range []string{"ass", "vtt"} {
		t.Run("subtitle-"+ext, func(t *testing.T) {
			input := filepath.Join(dir, "words.srt")
			if err := os.WriteFile(input, []byte("1\n00:00:00,000 --> 00:00:01,500\nKubeReel\n"), 0600); err != nil {
				t.Fatal(err)
			}
			converted := filepath.Join(dir, "words."+ext)
			runFFmpegTestHelper(t, "-i", input, converted)
			key := "subs/quote'[:]." + ext
			putFileIntoStore(t, store, key, converted)
			req := Request{Operation: OpRenderMP4, Inputs: []string{"source.mp4"}, SubtitleInput: key}
			if err := renderer.Render(ctx, store, req, "subtitle-"+ext+".mp4"); err != nil {
				t.Fatal(err)
			}
		})
	}

	for _, preset := range []string{"fast", "balanced", "quality"} {
		t.Run("still-"+preset, func(t *testing.T) {
			req := Request{Operation: OpRenderMP4, Inputs: []string{"logo.png"}, DurationSeconds: 0.5, FPS: 24, Width: 64, Height: 64, Preset: preset}
			if err := renderer.Render(ctx, store, req, "still-"+preset+".mp4"); err != nil {
				t.Fatal(err)
			}
		})
	}
	t.Run("short-background-keeps-video", func(t *testing.T) {
		req := Request{Operation: OpRenderMP4, Inputs: []string{"source.mp4"}, AudioInput: "music.wav"}
		if err := renderer.Render(ctx, store, req, "short-background.mp4"); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("no-audio-to-mix", func(t *testing.T) {
		req := Request{Operation: OpRenderMP4, Inputs: []string{"logo.png"}, DurationSeconds: 1, AudioInput: "music.wav", AudioMode: "mix"}
		if err := renderer.Render(ctx, store, req, "invalid-mix.mp4"); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("error=%v", err)
		}
	})
	t.Run("overlay-outside-canvas", func(t *testing.T) {
		req := Request{Operation: OpRenderMP4, Inputs: []string{"source.mp4"}, Overlay: &ImageOverlay{Input: "logo.png", X: 320, Width: 16, Height: 16}}
		if err := renderer.Render(ctx, store, req, "invalid-overlay.mp4"); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("error=%v", err)
		}
	})
	if _, err := os.Stat(filepath.Join(root, "invalid-overlay.mp4")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed render published an output")
	}
}

func decodeFixture(t *testing.T, ctx context.Context, filename string, args ...string) []byte {
	t.Helper()
	command := append([]string{"-v", "error", "-threads", "1", "-i", filename}, args...)
	command = append(command, "pipe:1")
	out, err := exec.CommandContext(ctx, "ffmpeg", command...).Output()
	if err != nil {
		t.Fatal(fmt.Errorf("decode rendered fixture: %w", err))
	}
	return out
}

func toneAmplitude(raw []byte, hz float64) float64 {
	real, imag := 0.0, 0.0
	count := len(raw) / 2
	for i := 0; i < count; i++ {
		sample := float64(int16(binary.LittleEndian.Uint16(raw[i*2:i*2+2]))) / 32768
		phase := 2 * math.Pi * hz * float64(i) / 44100
		real += sample * math.Cos(phase)
		imag += sample * math.Sin(phase)
	}
	return 2 * math.Hypot(real, imag) / float64(count)
}
