package renderer

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"
)

// MediaInfo contains the bounded metadata needed to validate an uploaded source.
type MediaInfo struct {
	Format          string        `json:"format"`
	DurationSeconds float64       `json:"durationSeconds"`
	Streams         []MediaStream `json:"streams"`
}

type MediaStream struct {
	Packets int64  `json:"packets,omitempty"`
	Kind    string `json:"kind"`
	Codec   string `json:"codec"`
	Width   int    `json:"width,omitempty"`
	Height  int    `json:"height,omitempty"`
}

// InspectFile probes one staged file using an explicit demuxer and file-only I/O.
func (r *Renderer) InspectFile(ctx context.Context, filename, demuxer string) (MediaInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// These are single-file demuxers used by the upload allowlist.
	allowed := []string{"mov", "matroska", "avi", "mp3", "wav", "aac", "ogg", "flac", "png_pipe", "jpeg_pipe", "webp_pipe", "srt", "ass", "webvtt"}
	if !slices.Contains(allowed, demuxer) {
		return MediaInfo{}, fmt.Errorf("unsupported media demuxer")
	}
	args := []string{
		"-v", "error", "-max_alloc", "67108864", "-protocol_whitelist", "file",
		"-threads", "1", "-f", demuxer, "-show_entries", "format=format_name,duration:stream=codec_type,codec_name,width,height,nb_read_packets",
		"-print_format", "json", "-i", filename,
	}
	if slices.Contains([]string{"srt", "ass", "webvtt"}, demuxer) {
		args = append([]string{"-count_packets"}, args...)
	}
	raw, err := r.runCommandOutput(ctx, r.ffprobeBinary(), args, "inspect uploaded media")
	if err != nil {
		return MediaInfo{}, err
	}
	var parsed struct {
		Format struct {
			Name     string `json:"format_name"`
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			Packets string `json:"nb_read_packets"`
			Kind    string `json:"codec_type"`
			Codec   string `json:"codec_name"`
			Width   int    `json:"width"`
			Height  int    `json:"height"`
		} `json:"streams"`
	}
	if err = json.Unmarshal(raw, &parsed); err != nil {
		return MediaInfo{}, fmt.Errorf("decode media metadata: %w", err)
	}
	if len(parsed.Streams) == 0 || len(parsed.Streams) > 32 {
		return MediaInfo{}, fmt.Errorf("media must have between 1 and 32 streams")
	}
	info := MediaInfo{Format: parsed.Format.Name, Streams: make([]MediaStream, 0, len(parsed.Streams))}
	duration := parsed.Format.Duration
	if duration == "" || duration == "N/A" {
		duration = "0"
	}
	info.DurationSeconds, err = strconv.ParseFloat(duration, 64)
	if err != nil || math.IsInf(info.DurationSeconds, 0) || math.IsNaN(info.DurationSeconds) || info.DurationSeconds < 0 || info.DurationSeconds > 86400 {
		return MediaInfo{}, fmt.Errorf("invalid media duration")
	}

	for _, stream := range parsed.Streams {
		if stream.Width < 0 || stream.Width > 8192 || stream.Height < 0 || stream.Height > 8192 {
			return MediaInfo{}, fmt.Errorf("source dimensions exceed 8192 pixels")
		}
		packets, _ := strconv.ParseInt(stream.Packets, 10, 64)
		info.Streams = append(info.Streams, MediaStream{Kind: stream.Kind, Codec: stream.Codec, Width: stream.Width, Height: stream.Height, Packets: packets})
	}
	return info, nil
}
