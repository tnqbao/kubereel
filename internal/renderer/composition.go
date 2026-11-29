package renderer

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/tnqbao/kubereel/internal/storage"
)

func sourceDemuxer(key string) string {
	switch strings.ToLower(path.Ext(key)) {
	case ".mp4", ".mov", ".m4v", ".m4a":
		return "mov"
	case ".mkv", ".webm":
		return "matroska"
	case ".jpg", ".jpeg":
		return "jpeg_pipe"
	case ".png":
		return "png_pipe"
	case ".webp":
		return "webp_pipe"
	case ".vtt":
		return "webvtt"
	default:
		return strings.TrimPrefix(strings.ToLower(path.Ext(key)), ".")
	}
}

func imageCodec(key string) string {
	switch strings.ToLower(path.Ext(key)) {
	case ".png":
		return "png"
	case ".webp":
		return "webp"
	default:
		return "mjpeg"
	}
}

func (r *Renderer) probeSource(ctx context.Context, filename, key string) (probedMedia, error) {
	demuxer := sourceDemuxer(key)
	info, err := r.InspectFile(ctx, filename, demuxer)
	if err != nil {
		return probedMedia{}, err
	}
	if hasDisallowedFormat(info.Format) {
		return probedMedia{}, fmt.Errorf("disallowed media container format %q", info.Format)
	}
	item := probedMedia{localPath: filename, duration: info.DurationSeconds, demuxer: demuxer, image: isImageKey(key)}
	if item.image {
		item.demuxer, item.codec = "image2", imageCodec(key)
	}
	for _, stream := range info.Streams {
		if stream.Kind == "video" && !item.hasVideo && stream.Width > 0 && stream.Height > 0 {
			item.hasVideo, item.width, item.height = true, stream.Width, stream.Height
		}
		if stream.Kind == "audio" {
			item.hasAudio = true
		}
	}
	return item, nil
}

// Subtitle conversion pins the input format before the ASS filter reads a fixed,
// locally generated filename. Uploaded text never enters a filter expression.
func (r *Renderer) stageComposition(ctx context.Context, store storage.Store, dir string, req Request) error {
	if err := r.stageOverlay(ctx, store, dir, req.Overlay); err != nil {
		return err
	}
	if req.SubtitleInput == "" {
		return nil
	}
	source := filepath.Join(dir, "subtitle.media")
	if err := stageArtifactLimit(ctx, store, req.SubtitleInput, source, 2<<20); err != nil {
		return fmt.Errorf("stage subtitles: %w", err)
	}
	info, err := r.InspectFile(ctx, source, sourceDemuxer(req.SubtitleInput))
	if err != nil {
		return fmt.Errorf("probe subtitles: %w", err)
	}
	if len(info.Streams) != 1 || info.Streams[0].Kind != "subtitle" || info.Streams[0].Packets < 1 {
		return fmt.Errorf("subtitles contain no readable events")
	}
	args := []string{"-nostdin", "-y", "-v", "error", "-max_alloc", "67108864", "-threads", "1", "-protocol_whitelist", "file", "-f", sourceDemuxer(req.SubtitleInput), "-i", source, "-map", "0:s:0", "-c:s", "ass", "-fs", "4194304", "-f", "ass", filepath.Join(dir, "captions.ass")}
	if err := r.runCommand(ctx, r.ffmpegBinary(), args, "normalize subtitles"); err != nil {
		return err
	}
	stat, err := os.Stat(filepath.Join(dir, "captions.ass"))
	if err != nil {
		return fmt.Errorf("stat normalized subtitles: %w", err)
	}
	if stat.Size() >= 4<<20 {
		return storage.ErrTooLarge
	}
	return nil
}

func (r *Renderer) stageOverlay(ctx context.Context, store storage.Store, dir string, overlay *ImageOverlay) error {
	if overlay == nil {
		return nil
	}
	key := overlay.Input
	filename := filepath.Join(dir, "overlay.media")
	if err := stageArtifactLimit(ctx, store, key, filename, 32<<20); err != nil {
		return fmt.Errorf("stage overlay: %w", err)
	}
	item, err := r.probeSource(ctx, filename, key)
	if err != nil {
		return fmt.Errorf("probe overlay: %w", err)
	}
	if !item.hasVideo {
		return fmt.Errorf("overlay contains no image stream")
	}
	return nil
}

func allHaveAudio(inputs []probedMedia) bool {
	for _, item := range inputs {
		if !item.hasAudio {
			return false
		}
	}
	return len(inputs) > 0
}

func renderFPS(req Request) int {
	if req.FPS > 0 {
		return req.FPS
	}
	return defaultConcatFPS
}

func cpuPreset(name string) (string, string) {
	switch name {
	case "balanced":
		return "medium", "23"
	case "quality":
		return "slow", "18"
	default:
		return "veryfast", "23"
	}
}

func compositionGraph(req Request, inputs []probedMedia, audioPath string, width, height int) (string, string, string) {
	sourceAudio := allHaveAudio(inputs) && (audioPath == "" || req.AudioMode == "mix")
	var filters []string
	video, audio := "[outv]", ""
	if len(inputs) == 1 {
		filters = append(filters, "[0:v:0]"+scaleAndPadFilter(width, height, req.FPS)+",setpts=PTS-STARTPTS[outv]")
	}
	if len(inputs) > 1 {
		filters = append(filters, buildConcatFilterGraph(inputs, width, height, renderFPS(req), sourceAudio))
	}
	if sourceAudio && len(inputs) == 1 {
		filters = append(filters, "[0:a:0]asetpts=PTS-STARTPTS[outa]")
	}
	if sourceAudio {
		audio = "[outa]"
	}
	index := len(inputs)
	if audioPath != "" {
		index++
	}
	if req.Overlay != nil {
		item := req.Overlay
		filters = append(filters, fmt.Sprintf("[%d:v:0]scale=%d:%d,format=rgba[logo]", index, item.Width, item.Height))
		filters = append(filters, fmt.Sprintf("%s[logo]overlay=x=%d:y=%d:eof_action=repeat[overlaid]", video, item.X, item.Y))
		video = "[overlaid]"
	}
	if req.SubtitleInput != "" {
		filters = append(filters, video+"ass=filename=captions.ass[subtitled]")
		video = "[subtitled]"
	}
	if audioPath == "" {
		return strings.Join(filters, ";"), video, audio
	}
	volume := 1.0
	if req.AudioVolume != nil {
		volume = *req.AudioVolume
	}
	filters = append(filters, fmt.Sprintf("[%d:a:0]asetpts=PTS-STARTPTS,volume=%s,apad[music]", len(inputs), strconv.FormatFloat(volume, 'f', 6, 64)))
	if req.AudioMode != "mix" {
		return strings.Join(filters, ";"), video, "[music]"
	}
	filters = append(filters, audio+"[music]amix=inputs=2:duration=first:dropout_transition=0:normalize=0,alimiter=limit=0.95:level=0[mixed]")
	return strings.Join(filters, ";"), video, "[mixed]"
}

func outputDuration(req Request, inputs []probedMedia) (float64, error) {
	sources := make([]MediaInfo, 0, len(inputs))
	for _, item := range inputs {
		sources = append(sources, MediaInfo{DurationSeconds: item.duration})
	}
	return OutputDuration(req, sources)
}

// OutputDuration resolves a scene timeline from immutable source metadata.
func OutputDuration(req Request, sources []MediaInfo) (float64, error) {
	if len(req.Inputs) == 0 || len(req.Inputs) != len(sources) {
		return 0, ErrInvalidRequest
	}
	if isImageKey(req.Inputs[0]) {
		return req.DurationSeconds, nil
	}
	available := -req.StartSeconds
	for _, item := range sources {
		available += item.DurationSeconds
	}
	if !isFiniteRange(available, MinDurationSeconds, MaxDurationSeconds) {
		return 0, fmt.Errorf("%w: invalid source duration or trim starts beyond the source", ErrInvalidRequest)
	}
	if req.DurationSeconds > 0 && req.DurationSeconds < available {
		return req.DurationSeconds, nil
	}
	return available, nil
}
