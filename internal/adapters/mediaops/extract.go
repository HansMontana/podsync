package mediaops

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/HansMontana/podsync/internal/application/deviceport"
)

const maxToolDiagnosticSize = 8 << 10

type audioOutputFormat struct {
	extension string
	muxer     string
}

// These codecs are supported by Rockbox on the iPod mini 2G. Everything else
// that FFmpeg can decode is converted to MP3.
var rockboxAudioFormats = map[string]audioOutputFormat{
	"aac":       {extension: ".m4a", muxer: "ipod"},
	"ac3":       {extension: ".ac3", muxer: "ac3"},
	"adx":       {extension: ".adx", muxer: "adx"},
	"alac":      {extension: ".m4a", muxer: "ipod"},
	"atrac3":    {extension: ".rm", muxer: "rm"},
	"cook":      {extension: ".rm", muxer: "rm"},
	"flac":      {extension: ".flac", muxer: "flac"},
	"mp1":       {extension: ".mp1", muxer: "mp3"},
	"mp2":       {extension: ".mp2", muxer: "mp2"},
	"mp3":       {extension: ".mp3", muxer: "mp3"},
	"opus":      {extension: ".opus", muxer: "opus"},
	"speex":     {extension: ".spx", muxer: "spx"},
	"vorbis":    {extension: ".ogg", muxer: "ogg"},
	"wavpack":   {extension: ".wv", muxer: "wv"},
	"wmav1":     {extension: ".wma", muxer: "asf"},
	"wmav2":     {extension: ".wma", muxer: "asf"},
	"wmapro":    {extension: ".wma", muxer: "asf"},
	"tta":       {extension: ".tta", muxer: "tta"},
	"pcm_alaw":  {extension: ".wav", muxer: "wav"},
	"pcm_mulaw": {extension: ".wav", muxer: "wav"},
	"pcm_s8":    {extension: ".wav", muxer: "wav"},
	"pcm_s16be": {extension: ".wav", muxer: "wav"},
	"pcm_s16le": {extension: ".wav", muxer: "wav"},
	"pcm_s24be": {extension: ".wav", muxer: "wav"},
	"pcm_s24le": {extension: ".wav", muxer: "wav"},
	"pcm_s32be": {extension: ".wav", muxer: "wav"},
	"pcm_s32le": {extension: ".wav", muxer: "wav"},
	"pcm_u8":    {extension: ".wav", muxer: "wav"},
	"pcm_u16be": {extension: ".wav", muxer: "wav"},
	"pcm_u16le": {extension: ".wav", muxer: "wav"},
	"pcm_u24be": {extension: ".wav", muxer: "wav"},
	"pcm_u24le": {extension: ".wav", muxer: "wav"},
	"pcm_u32be": {extension: ".wav", muxer: "wav"},
	"pcm_u32le": {extension: ".wav", muxer: "wav"},
}

func extractVideoAudio(ctx context.Context, inputPath, stagingDir string) (string, string, error) {
	return extractVideoAudioWithProgress(ctx, inputPath, stagingDir, nil)
}

func extractVideoAudioWithProgress(ctx context.Context, inputPath, stagingDir string, progress deviceport.MediaProcessingReporter) (string, string, error) {
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		return "", "", fmt.Errorf("find ffprobe: %w", err)
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return "", "", fmt.Errorf("find ffmpeg: %w", err)
	}
	codec, err := probeAudioCodecWithProgress(ctx, ffprobe, inputPath, progress)
	if err != nil {
		return "", "", err
	}
	if format, supported := rockboxAudioFormats[codec]; supported {
		output, copyErr := runAudioConversionWithProgress(ctx, ffmpeg, inputPath, stagingDir, format, true, progress)
		if copyErr == nil {
			return output, format.extension, nil
		}
		mp3, encodeErr := runAudioConversionWithProgress(ctx, ffmpeg, inputPath, stagingDir, audioOutputFormat{extension: ".mp3", muxer: "mp3"}, false, progress)
		if encodeErr == nil {
			return mp3, ".mp3", nil
		}
		return "", "", fmt.Errorf("copy %s audio failed (%v), and MP3 fallback failed: %w", codec, copyErr, encodeErr)
	}
	output, err := runAudioConversionWithProgress(ctx, ffmpeg, inputPath, stagingDir, audioOutputFormat{extension: ".mp3", muxer: "mp3"}, false, progress)
	if err != nil {
		return "", "", fmt.Errorf("encode %s audio to MP3: %w", codec, err)
	}
	return output, ".mp3", nil
}

func probeAudioCodec(ctx context.Context, ffprobe, inputPath string) (string, error) {
	return probeAudioCodecWithProgress(ctx, ffprobe, inputPath, nil)
}

func probeAudioCodecWithProgress(ctx context.Context, ffprobe, inputPath string, progress deviceport.MediaProcessingReporter) (string, error) {
	command := exec.CommandContext(ctx, ffprobe,
		"-v", "error",
		"-protocol_whitelist", "file,pipe",
		"-select_streams", "a:0",
		"-show_entries", "stream=codec_name",
		"-of", "default=noprint_wrappers=1:nokey=1",
		inputPath,
	)
	var output, diagnostic limitedBuffer
	command.Stdout = &output
	command.Stderr = &diagnostic
	reportMediaProcessing(progress, "FFprobe audio validation", deviceport.MediaProcessingStarted, nil)
	runErr := command.Run()
	if runErr != nil {
		reportMediaProcessing(progress, "FFprobe audio validation", deviceport.MediaProcessingCompleted, runErr)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("probe video audio: %w: %s", runErr, diagnostic.String())
	}
	codec := strings.ToLower(strings.TrimSpace(strings.SplitN(output.String(), "\n", 2)[0]))
	if codec == "" {
		err := fmt.Errorf("video has no audio stream")
		reportMediaProcessing(progress, "FFprobe audio validation", deviceport.MediaProcessingCompleted, err)
		return "", err
	}
	reportMediaProcessing(progress, "FFprobe audio validation", deviceport.MediaProcessingCompleted, nil)
	return codec, nil
}

func runAudioConversion(ctx context.Context, ffmpeg, inputPath, stagingDir string, format audioOutputFormat, copyStream bool) (string, error) {
	return runAudioConversionWithProgress(ctx, ffmpeg, inputPath, stagingDir, format, copyStream, nil)
}

func runAudioConversionWithProgress(ctx context.Context, ffmpeg, inputPath, stagingDir string, format audioOutputFormat, copyStream bool, progress deviceport.MediaProcessingReporter) (string, error) {
	if err := os.MkdirAll(stagingDir, 0o755); err != nil {
		return "", fmt.Errorf("create extraction staging directory: %w", err)
	}
	output, err := os.CreateTemp(stagingDir, "podsync-audio-*"+format.extension)
	if err != nil {
		return "", fmt.Errorf("create extracted audio: %w", err)
	}
	outputPath := output.Name()
	if err := output.Close(); err != nil {
		_ = os.Remove(outputPath)
		return "", fmt.Errorf("close extracted audio: %w", err)
	}
	installed := false
	defer func() {
		if !installed {
			_ = os.Remove(outputPath)
		}
	}()

	args := []string{
		"-nostdin", "-hide_banner", "-loglevel", "error", "-y",
		"-protocol_whitelist", "file,pipe",
		"-i", inputPath,
		"-map", "0:a:0", "-map_metadata", "-1", "-vn",
	}
	if copyStream {
		args = append(args, "-c:a", "copy")
	} else {
		args = append(args, "-c:a", "libmp3lame", "-b:a", "128k")
	}
	args = append(args, "-f", format.muxer, outputPath)
	command := exec.CommandContext(ctx, ffmpeg, args...)
	var diagnostic limitedBuffer
	command.Stdout = io.Discard
	command.Stderr = &diagnostic
	operation := "FFmpeg audio conversion"
	if copyStream {
		operation = "FFmpeg stream copy"
	} else if format.extension == ".mp3" {
		operation = "FFmpeg MP3 encoding"
	}
	reportMediaProcessing(progress, operation, deviceport.MediaProcessingStarted, nil)
	runErr := command.Run()
	if runErr != nil {
		reportMediaProcessing(progress, operation, deviceport.MediaProcessingCompleted, runErr)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("run ffmpeg: %w: %s", runErr, diagnostic.String())
	}
	info, err := os.Stat(outputPath)
	if err != nil {
		reportMediaProcessing(progress, operation, deviceport.MediaProcessingCompleted, err)
		return "", fmt.Errorf("inspect extracted audio: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		err := fmt.Errorf("ffmpeg produced no usable audio file")
		reportMediaProcessing(progress, operation, deviceport.MediaProcessingCompleted, err)
		return "", err
	}
	reportMediaProcessing(progress, operation, deviceport.MediaProcessingCompleted, nil)
	installed = true
	return outputPath, nil
}

func reportMediaProcessing(report deviceport.MediaProcessingReporter, name string, stage deviceport.MediaProcessingStage, err error) {
	if report != nil {
		report(deviceport.MediaProcessingEvent{Stage: stage, Name: name, Err: err})
	}
}

type limitedBuffer struct {
	bytes.Buffer
}

func (buffer *limitedBuffer) Write(value []byte) (int, error) {
	originalLength := len(value)
	remaining := maxToolDiagnosticSize - buffer.Len()
	if remaining > 0 {
		if len(value) > remaining {
			value = value[:remaining]
		}
		_, _ = buffer.Buffer.Write(value)
	}
	return originalLength, nil
}
