package renderer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tnqbao/kubereel/internal/storage"
)

const (
	defaultConcatFPS = 24
	maxCommandStderr = 16 << 10
)

var disallowedFormats = []string{
	"hls",
	"applehttp",
	"concat",
	"dash",
	"rtsp",
	"rtp",
	"sdp",
	"sap",
	"image2",
}

// Renderer runs controlled FFmpeg media operations inside an isolated scratch directory.
type Renderer struct {
	TempDir        string
	OutputMaxBytes int64
	FFmpegPath     string
	FFprobePath    string
}

type probedMedia struct {
	duration  float64
	localPath string
	width     int
	height    int
	hasVideo  bool
	hasAudio  bool
	image     bool
	demuxer   string
	codec     string
}

type ffprobeOutput struct {
	Format struct {
		FormatName string `json:"format_name"`
		Duration   string `json:"duration"`
	} `json:"format"`
	Streams []struct {
		FrameRate string `json:"r_frame_rate"`
		CodecType string `json:"codec_type"`
		CodecName string `json:"codec_name"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
	} `json:"streams"`
}

// New returns a Renderer configured to invoke ffmpeg and ffprobe from PATH.
func New() *Renderer {
	return &Renderer{
		FFmpegPath:  "ffmpeg",
		FFprobePath: "ffprobe",
	}
}

// RenderFile reads a JSON render specification from store and writes the rendered MP4 to outputKey.
func (r *Renderer) RenderFile(ctx context.Context, store storage.Store, requestKey, outputKey string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if store == nil {
		return fmt.Errorf("artifact storage is required")
	}

	rawRequest, err := readBoundedRequest(ctx, store, requestKey)
	if err != nil {
		return err
	}

	req, err := DecodeRequest(rawRequest)
	if err != nil {
		return err
	}

	return r.Render(ctx, store, req, outputKey)
}

// Render validates req, stages inputs locally, runs FFmpeg without a shell, validates the MP4, and publishes it.
func (r *Renderer) Render(ctx context.Context, store storage.Store, req Request, outputKey string) (renderErr error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if store == nil {
		return fmt.Errorf("artifact storage is required")
	}

	if err := ValidateRequest(req); err != nil {
		return err
	}
	if err := ValidateOutputKey(outputKey); err != nil {
		return err
	}

	if r.outputLimit() < 1024 || r.outputLimit() > 1<<30 {
		return fmt.Errorf("invalid render output byte limit")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Hour)
	defer cancel()
	workDir, err := os.MkdirTemp(r.tempDir(), "kubereel-render-*")
	if err != nil {
		return fmt.Errorf("create render scratch directory: %w", err)
	}
	defer func() {
		renderErr = errors.Join(renderErr, os.RemoveAll(workDir))
	}()

	videoInputs, audioPath, err := r.stageAndProbeInputs(ctx, store, workDir, req)
	if err != nil {
		return err
	}

	duration, err := outputDuration(req, videoInputs)
	if err != nil {
		return err
	}
	req.DurationSeconds = duration
	if err := r.stageComposition(ctx, store, workDir, req); err != nil {
		return err
	}
	targetWidth, targetHeight := resolveTargetDimensions(req, videoInputs[0])
	if req.Overlay != nil && (req.Overlay.X+req.Overlay.Width > targetWidth || req.Overlay.Y+req.Overlay.Height > targetHeight) {
		return fmt.Errorf("%w: overlay exceeds output canvas", ErrInvalidRequest)
	}
	if req.AudioMode == "mix" && !allHaveAudio(videoInputs) {
		return fmt.Errorf("%w: audio mixing requires an audio stream in every visual input", ErrInvalidRequest)
	}
	expectAudio := audioPath != "" || allHaveAudio(videoInputs)
	outputPath := filepath.Join(workDir, "output.mp4")

	args := buildFFmpegArgs(req, videoInputs, audioPath, outputPath, targetWidth, targetHeight, r.outputLimit())
	if err := r.runCommandInDir(ctx, workDir, r.ffmpegBinary(), args, "ffmpeg render"); err != nil {
		return err
	}

	req.Width, req.Height = targetWidth, targetHeight
	if _, err := r.ValidateOutput(ctx, outputPath, req, expectAudio); err != nil {
		return err
	}

	return publishRenderedMP4(ctx, store, outputPath, outputKey)
}

func (r *Renderer) ffmpegBinary() string {
	if r != nil && r.FFmpegPath != "" {
		return r.FFmpegPath
	}

	return "ffmpeg"
}

func (r *Renderer) ffprobeBinary() string {
	if r != nil && r.FFprobePath != "" {
		return r.FFprobePath
	}

	return "ffprobe"
}

func (r *Renderer) stageAndProbeInputs(
	ctx context.Context,
	store storage.Store,
	workDir string,
	req Request,
) ([]probedMedia, string, error) {
	videoInputs := make([]probedMedia, 0, len(req.Inputs))

	for index, key := range req.Inputs {
		localPath := filepath.Join(workDir, fmt.Sprintf("input-%d.media", index))
		if err := stageArtifact(ctx, store, key, localPath); err != nil {
			return nil, "", fmt.Errorf("stage video input %d: %w", index, err)
		}

		probed, err := r.probeSource(ctx, localPath, key)
		if err != nil {
			return nil, "", fmt.Errorf("probe video input %d: %w", index, err)
		}
		if !probed.hasVideo {
			return nil, "", fmt.Errorf("video input %d contains no video stream", index)
		}

		videoInputs = append(videoInputs, probed)
	}

	if req.AudioInput == "" {
		return videoInputs, "", nil
	}

	audioPath := filepath.Join(workDir, "audio.media")
	if err := stageArtifact(ctx, store, req.AudioInput, audioPath); err != nil {
		return nil, "", fmt.Errorf("stage audio input: %w", err)
	}

	probedAudio, err := r.probeSource(ctx, audioPath, req.AudioInput)
	if err != nil {
		return nil, "", fmt.Errorf("probe audio input: %w", err)
	}
	if !probedAudio.hasAudio {
		return nil, "", fmt.Errorf("audio input contains no audio stream")
	}

	return videoInputs, audioPath, nil
}

func stageArtifact(ctx context.Context, store storage.Store, key, destPath string) (stageErr error) {
	return stageArtifactLimit(ctx, store, key, destPath, 1<<30)
}

func stageArtifactLimit(ctx context.Context, store storage.Store, key, destPath string, limit int64) (stageErr error) {
	source, err := store.Open(ctx, key)
	if err != nil {
		return err
	}
	defer func() {
		stageErr = errors.Join(stageErr, source.Close())
	}()

	dest, err := os.OpenFile(destPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() {
		if dest != nil {
			stageErr = errors.Join(stageErr, dest.Close())
		}
	}()

	if _, err := storage.CopyBounded(ctx, dest, source, limit); err != nil {
		return err
	}

	closeErr := dest.Close()
	dest = nil

	return closeErr
}

func hasDisallowedFormat(formatList string) bool {
	for _, name := range strings.Split(strings.ToLower(formatList), ",") {
		trimmed := strings.TrimSpace(name)
		if slices.Contains(disallowedFormats, trimmed) {
			return true
		}
	}

	return false
}

func resolveTargetDimensions(req Request, firstInput probedMedia) (int, int) {
	if req.Width > 0 && req.Height > 0 {
		return req.Width, req.Height
	}

	if preset, ok := aspectRatioPresets[req.AspectRatio]; ok {
		return preset[0], preset[1]
	}

	return clampEvenDimension(firstInput.width), clampEvenDimension(firstInput.height)
}

func clampEvenDimension(value int) int {
	even := (value / 2) * 2
	if even < MinDimension {
		return MinDimension
	}
	if even > MaxDimension {
		return MaxDimension
	}

	return even
}

func buildFFmpegArgs(req Request, inputs []probedMedia, audioPath, outputPath string, width, height int, maxBytes int64) []string {
	args := []string{"-nostdin", "-y", "-v", "error", "-max_alloc", "67108864", "-filter_threads", "1", "-filter_complex_threads", "1"}
	for index, item := range inputs {
		if index == 0 && len(inputs) == 1 && req.StartSeconds > 0 {
			args = append(args, "-ss", formatSeconds(req.StartSeconds))
		}
		if item.image {
			args = append(args, "-loop", "1", "-framerate", strconv.Itoa(renderFPS(req)), "-pattern_type", "none", "-c:v", item.codec)
		}
		args = append(args, "-threads", "1", "-protocol_whitelist", "file", "-f", item.demuxer, "-i", item.localPath)
	}
	if audioPath != "" {
		if req.LoopAudio {
			args = append(args, "-stream_loop", "-1")
		}
		args = append(args, "-threads", "1", "-protocol_whitelist", "file", "-f", sourceDemuxer(req.AudioInput), "-i", audioPath)
	}
	if req.Overlay != nil {
		args = append(args, "-threads", "1", "-protocol_whitelist", "file", "-f", "image2", "-pattern_type", "none", "-c:v", imageCodec(req.Overlay.Input), "-i", filepath.Join(filepath.Dir(outputPath), "overlay.media"))
	}
	graph, video, audio := compositionGraph(req, inputs, audioPath, width, height)
	args = append(args, "-filter_complex", graph, "-map", video)
	if audio == "" {
		args = append(args, "-an")
	}
	if audio != "" {
		args = append(args, "-map", audio, "-c:a", "aac", "-b:a", "128k")
	}
	if req.DurationSeconds > 0 {
		args = append(args, "-t", formatSeconds(req.DurationSeconds))
	}
	preset, crf := cpuPreset(req.Preset)
	return append(args, "-c:v", "libx264", "-threads", "2", "-preset", preset, "-crf", crf, "-pix_fmt", "yuv420p", "-movflags", "+faststart", "-fs", strconv.FormatInt(maxBytes, 10), "-f", "mp4", outputPath)
}

func buildConcatFilterGraph(inputs []probedMedia, width, height, fps int, concatAudio bool) string {
	var builder strings.Builder
	baseFilter := scaleAndPadFilter(width, height, fps)

	for i := range inputs {
		idx := strconv.Itoa(i)
		builder.WriteString("[" + idx + ":v:0]" + baseFilter + ",setpts=PTS-STARTPTS[v" + idx + "];")
		if concatAudio {
			builder.WriteString("[" + idx + ":a:0]aformat=sample_fmts=fltp:sample_rates=44100:channel_layouts=stereo,asetpts=PTS-STARTPTS[a" + idx + "];")
		}
	}

	for i := range inputs {
		idx := strconv.Itoa(i)
		builder.WriteString("[v" + idx + "]")
		if concatAudio {
			builder.WriteString("[a" + idx + "]")
		}
	}

	audioFlag := "0"
	outputPads := "[outv]"
	if concatAudio {
		audioFlag = "1"
		outputPads = "[outv][outa]"
	}

	builder.WriteString("concat=n=" + strconv.Itoa(len(inputs)) + ":v=1:a=" + audioFlag + outputPads)
	return builder.String()
}

func scaleAndPadFilter(width, height, fps int) string {
	w := strconv.Itoa(width)
	h := strconv.Itoa(height)
	filter := "scale=" + w + ":" + h + ":force_original_aspect_ratio=decrease,pad=" + w + ":" + h + ":(ow-iw)/2:(oh-ih)/2,setsar=1"
	if fps > 0 {
		filter += ",fps=" + strconv.Itoa(fps)
	}

	return filter + ",format=yuv420p"
}

func formatSeconds(seconds float64) string {
	return strconv.FormatFloat(seconds, 'f', 3, 64)
}

// ValidateOutput checks the file container, streams and immutable expected settings.
func (r *Renderer) ValidateOutput(ctx context.Context, outputPath string, req Request, expectAudio bool) (MediaInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	file, err := os.Open(outputPath)
	if err != nil {
		return MediaInfo{}, fmt.Errorf("open rendered MP4: %w", err)
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return MediaInfo{}, fmt.Errorf("stat rendered MP4: %w", err)
	}

	if info.Size() >= r.outputLimit() {
		return MediaInfo{}, storage.ErrTooLarge
	}
	if err := validateMP4Reader(ctx, file, info.Size()); err != nil {
		return MediaInfo{}, fmt.Errorf("validate rendered MP4 container: %w", err)
	}

	return r.verifyRenderedStreams(ctx, outputPath, req, req.Width, req.Height, expectAudio)
}

func (r *Renderer) verifyRenderedStreams(
	ctx context.Context,
	outputPath string,
	req Request,
	expectedWidth, expectedHeight int,
	expectAudio bool,
) (MediaInfo, error) {
	args := []string{
		"-v", "error", "-threads", "1", "-max_alloc", "67108864", "-protocol_whitelist", "file", "-f", "mov",
		"-print_format", "json", "-show_entries", "format=format_name,duration:stream=codec_type,codec_name,width,height,r_frame_rate", outputPath,
	}

	stdout, err := r.runCommandOutput(ctx, r.ffprobeBinary(), args, "ffprobe rendered output")
	if err != nil {
		return MediaInfo{}, err
	}

	var parsed ffprobeOutput
	if err := json.Unmarshal(stdout, &parsed); err != nil {
		return MediaInfo{}, fmt.Errorf("decode rendered output metadata: %w", err)
	}

	duration, err := strconv.ParseFloat(parsed.Format.Duration, 64)
	tolerance := 0.25
	if req.FPS > 0 {
		tolerance = math.Max(tolerance, 1/float64(req.FPS)+0.05)
	}
	if err != nil || !isFiniteRange(duration, MinDurationSeconds, MaxDurationSeconds+2) || math.Abs(duration-req.DurationSeconds) > tolerance {
		return MediaInfo{}, fmt.Errorf("rendered duration does not match the requested %.3f seconds", req.DurationSeconds)
	}
	if !strings.Contains(parsed.Format.FormatName, "mp4") {
		return MediaInfo{}, fmt.Errorf("rendered container %q is not MP4", parsed.Format.FormatName)
	}

	hasValidVideo := false
	hasValidAudio := false
	for _, stream := range parsed.Streams {
		if stream.CodecType == "video" && stream.CodecName == "h264" && stream.Width == expectedWidth && stream.Height == expectedHeight {
			hasValidVideo = req.FPS == 0 || matchesFPS(stream.FrameRate, req.FPS)
		}
		if stream.CodecType == "audio" && stream.CodecName == "aac" {
			hasValidAudio = true
		}
	}

	if !hasValidVideo {
		return MediaInfo{}, fmt.Errorf("rendered MP4 missing expected %dx%d h264 video stream", expectedWidth, expectedHeight)
	}
	if expectAudio && !hasValidAudio {
		return MediaInfo{}, fmt.Errorf("rendered MP4 missing expected aac audio stream")
	}

	info := MediaInfo{Format: parsed.Format.FormatName, DurationSeconds: duration, Streams: make([]MediaStream, 0, len(parsed.Streams))}
	for _, stream := range parsed.Streams {
		info.Streams = append(info.Streams, MediaStream{Kind: stream.CodecType, Codec: stream.CodecName, Width: stream.Width, Height: stream.Height})
	}
	return info, nil
}

func publishRenderedMP4(ctx context.Context, store storage.Store, localPath, outputKey string) (pubErr error) {
	file, err := os.Open(localPath)
	if err != nil {
		return fmt.Errorf("open rendered output: %w", err)
	}
	defer func() {
		pubErr = errors.Join(pubErr, file.Close())
	}()

	return store.Put(ctx, outputKey, file)
}

func (r *Renderer) runCommand(ctx context.Context, binary string, args []string, label string) error {
	_, err := r.runCommandOutput(ctx, binary, args, label)
	return err
}

func (r *Renderer) runCommandOutput(ctx context.Context, binary string, args []string, label string) ([]byte, error) {
	return r.runCommandOutputInDir(ctx, "", binary, args, label)
}

func (r *Renderer) runCommandInDir(ctx context.Context, dir, binary string, args []string, label string) error {
	_, err := r.runCommandOutputInDir(ctx, dir, binary, args, label)
	return err
}

func (r *Renderer) runCommandOutputInDir(ctx context.Context, dir, binary string, args []string, label string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = dir

	stdout := limitedBuffer{limit: 1 << 20}
	var stderr limitedBuffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if stdout.overflow {
		return nil, fmt.Errorf("%s output exceeds metadata limit", label)
	}
	if err == nil && stderr.buf.Len() == 0 {
		return stdout.buf.Bytes(), nil
	}

	detail := strings.TrimSpace(stderr.String())
	if err == nil {
		return nil, fmt.Errorf("%s reported media errors: %s", label, detail)
	}
	if detail != "" {
		return nil, fmt.Errorf("%s: %w: %s", label, err, detail)
	}

	return nil, fmt.Errorf("%s: %w", label, err)
}

type limitedBuffer struct {
	buf      bytes.Buffer
	limit    int
	overflow bool
}

func (b *limitedBuffer) Write(data []byte) (int, error) {
	totalLen := len(data)
	limit := b.limit
	if limit == 0 {
		limit = maxCommandStderr
	}
	remaining := limit - b.buf.Len()
	if remaining <= 0 {
		b.overflow = b.overflow || totalLen > 0
		return totalLen, nil
	}
	if len(data) > remaining {
		b.overflow = true
		data = data[:remaining]
	}

	_, _ = b.buf.Write(data)
	return totalLen, nil
}

func (b *limitedBuffer) String() string {
	return b.buf.String()
}

func readBoundedRequest(ctx context.Context, store storage.Store, key string) ([]byte, error) {
	object, err := store.Open(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("open render request: %w", err)
	}

	data, readErr := io.ReadAll(io.LimitReader(object, maxRequestBytes+1))
	if err := errors.Join(readErr, object.Close()); err != nil {
		return nil, fmt.Errorf("read render request: %w", err)
	}

	if len(data) > maxRequestBytes {
		return nil, fmt.Errorf("%w: request exceeds %d bytes", ErrInvalidRequest, maxRequestBytes)
	}

	return data, nil
}

func matchesFPS(raw string, expected int) bool {
	num, den, ok := strings.Cut(raw, "/")
	if !ok {
		return false
	}
	n, err := strconv.ParseFloat(num, 64)
	if err != nil {
		return false
	}
	d, err := strconv.ParseFloat(den, 64)
	return err == nil && d > 0 && math.Abs(n/d-float64(expected)) < 0.01
}

func (r *Renderer) tempDir() string {
	if r == nil {
		return ""
	}
	return r.TempDir
}

func (r *Renderer) outputLimit() int64 {
	if r == nil || r.OutputMaxBytes == 0 {
		return 1 << 30
	}
	return r.OutputMaxBytes
}
