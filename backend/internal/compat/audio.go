package compat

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
	"regexp"
	"strconv"
	"strings"
)

const MaxAudioTracks = 8

// AudioPolicy is a room snapshot, independent of the encoder and its generations.
type AudioPolicy struct {
	AllowAlternate bool
	DefaultIndex   int
}

func (p AudioPolicy) Allows(index int) bool {
	return p.AllowAlternate || index == p.DefaultIndex
}

// AudioTrack describes a discovered source audio stream suitable for independent HLS renditions.
// StreamIdx is unexported so raw container indices stay internal.
type AudioTrack struct {
	ID         string  `json:"id"`                 // stable rendition ID ("a0", "a1", ...)
	Index      int     `json:"index"`              // 0-based audio ordinal for FFmpeg -map 0:a:<index>
	StreamIdx  int     `json:"-"`                  // raw container stream index
	Codec      string  `json:"codec"`              // lowercase ffprobe codec_name
	Language   string  `json:"language,omitempty"` // cleaned ISO tag when present
	Title      string  `json:"title,omitempty"`    // cleaned title tag when present
	Label      string  `json:"label"`              // unique disambiguated UI label
	Default    bool    `json:"default,omitempty"`  // ffprobe disposition.default == 1
	Channels   int     `json:"channels,omitempty"`
	SampleRate int     `json:"sampleRate,omitempty"`
	StartTime  float64 `json:"startTime,omitempty"`
	Compatible bool    `json:"compatible,omitempty"` // true for stereo 48kHz AAC copyable without transcode
}

var (
	audioAssetRe = regexp.MustCompile(`^a([0-7])(?:\.m3u8|-init(?:-\d{1,6})?\.mp4|-seg-\d{5,7}\.m4s)$`)
	isoLangNames = map[string]string{
		"eng": "English", "en": "English",
		"hin": "Hindi", "hi": "Hindi",
		"jpn": "Japanese", "ja": "Japanese",
		"spa": "Spanish", "es": "Spanish",
		"fra": "French", "fre": "French", "fr": "French",
		"deu": "German", "ger": "German", "de": "German",
		"por": "Portuguese", "pt": "Portuguese",
		"kor": "Korean", "ko": "Korean",
		"zho": "Chinese", "chi": "Chinese", "cmn": "Chinese", "zh": "Chinese",
		"yue": "Cantonese",
		"ara": "Arabic", "ar": "Arabic",
		"rus": "Russian", "ru": "Russian",
		"ita": "Italian", "it": "Italian",
		"tam": "Tamil", "ta": "Tamil",
		"tel": "Telugu", "te": "Telugu",
		"mal": "Malayalam", "ml": "Malayalam",
		"kan": "Kannada", "kn": "Kannada",
		"ben": "Bengali", "bn": "Bengali",
		"mar": "Marathi", "mr": "Marathi",
		"urd": "Urdu", "ur": "Urdu",
		"guj": "Gujarati", "gu": "Gujarati",
		"pan": "Punjabi", "pa": "Punjabi",
		"ori": "Odia", "ory": "Odia", "or": "Odia",
		"asm": "Assamese", "as": "Assamese",
		"nep": "Nepali", "ne": "Nepali",
		"sin": "Sinhala", "si": "Sinhala",
		"tur": "Turkish", "tr": "Turkish",
		"tha": "Thai", "th": "Thai",
		"vie": "Vietnamese", "vi": "Vietnamese",
		"ind": "Indonesian", "id": "Indonesian",
		"msa": "Malay", "may": "Malay", "ms": "Malay",
		"fil": "Filipino", "tgl": "Tagalog", "tl": "Tagalog",
		"pol": "Polish", "pl": "Polish",
		"nld": "Dutch", "dut": "Dutch", "nl": "Dutch",
		"swe": "Swedish", "sv": "Swedish",
		"nor": "Norwegian", "nob": "Norwegian", "nno": "Norwegian", "no": "Norwegian",
		"dan": "Danish", "da": "Danish",
		"fin": "Finnish", "fi": "Finnish",
		"ces": "Czech", "cze": "Czech", "cs": "Czech",
		"ell": "Greek", "gre": "Greek", "el": "Greek",
		"heb": "Hebrew", "he": "Hebrew",
		"hun": "Hungarian", "hu": "Hungarian",
		"ron": "Romanian", "rum": "Romanian", "ro": "Romanian",
		"ukr": "Ukrainian", "uk": "Ukrainian",
		"fas": "Persian", "per": "Persian", "fa": "Persian",
		"und": "Unknown",
	}
	promoDomainRe = regexp.MustCompile(`(?i)(https?://|www\.|^[a-z0-9-]+(?:\.[a-z0-9-]+)+$)`)
	genericTitleSet = map[string]bool{
		"track": true, "audio": true, "default": true, "main": true,
		"soundtrack": true, "stereo": true, "surround": true, "mono": true,
		"unknown": true, "und": true, "english": false,
	}
	genericIndexedRe = regexp.MustCompile(`(?i)^(?:audio|track|stream|ch(?:annel)?)\s*#?\d+$`)
	isoCodeRe        = regexp.MustCompile(`^[a-z]{2,3}$`)
)

// ParseAudioTrackAsset extracts the audio rendition index (0..7) for any a{k}.m3u8,
// a{k}-init[-batch].mp4, or a{k}-seg-*.m4s asset name.
func ParseAudioTrackAsset(asset string) (int, bool) {
	m := audioAssetRe.FindStringSubmatch(asset)
	if m == nil {
		return 0, false
	}
	idx, err := strconv.Atoi(m[1])
	return idx, err == nil
}

// SupportedMultiAudioCodec reports whether an audio stream can be safely copied or
// transcoded to stereo AAC-LC by the verified FFmpeg build.
func SupportedMultiAudioCodec(codec string) bool {
	c := strings.ToLower(strings.TrimSpace(codec))
	if c == "aac" || c == "mp3" || c == "opus" {
		return true
	}
	return SupportedAudioCodecs[c]
}

func lookupTagCI(tags map[string]string, keys ...string) string {
	for _, want := range keys {
		for k, v := range tags {
			if strings.EqualFold(k, want) {
				if trimmed := strings.TrimSpace(v); trimmed != "" {
					return trimmed
				}
			}
		}
	}
	return ""
}

func resolveLanguageName(lang, langIETF string) string {
	for _, raw := range []string{langIETF, lang} {
		tag := strings.ToLower(strings.TrimSpace(raw))
		if tag == "" {
			continue
		}
		if sep := strings.IndexAny(tag, "-_"); sep >= 0 {
			tag = tag[:sep]
		}
		if tag == "" || tag == "und" || tag == "mul" || tag == "zxx" || tag == "unk" {
			continue
		}
		if name, ok := isoLangNames[tag]; ok && name != "Unknown" {
			return name
		}
		if isoCodeRe.MatchString(tag) {
			return strings.ToUpper(tag)
		}
	}
	return ""
}

func isPromoOrGenericTitle(title string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return true
	}
	if promoDomainRe.MatchString(t) {
		return true
	}
	lower := strings.ToLower(t)
	if genericTitleSet[lower] || genericIndexedRe.MatchString(lower) {
		return true
	}
	return false
}

func baseAudioLabel(t AudioTrack, duplicateTitle bool) string {
	if name := resolveLanguageName(t.Language, ""); name != "" {
		return name
	}
	if t.Title != "" && !isPromoOrGenericTitle(t.Title) && !duplicateTitle {
		return t.Title
	}
	return fmt.Sprintf("Audio Track %d · %s", t.Index+1, strings.ToUpper(t.Codec))
}

func buildAudioLabels(tracks []AudioTrack) {
	titleCounts := make(map[string]int, len(tracks))
	for _, t := range tracks {
		if key := strings.ToLower(strings.TrimSpace(t.Title)); key != "" {
			titleCounts[key]++
		}
	}
	counts := make(map[string]int, len(tracks))
	bases := make([]string, len(tracks))
	for i, t := range tracks {
		dupTitle := len(tracks) >= 2 && titleCounts[strings.ToLower(strings.TrimSpace(t.Title))] > 1
		b := baseAudioLabel(t, dupTitle)
		bases[i] = b
		counts[b]++
	}
	seen := make(map[string]int, len(tracks))
	for i, t := range tracks {
		b := bases[i]
		if counts[b] > 1 {
			seen[b]++
			tk := strings.ToLower(strings.TrimSpace(t.Title))
			if t.Title != "" && !isPromoOrGenericTitle(t.Title) && titleCounts[tk] == 1 {
				tracks[i].Label = fmt.Sprintf("%s · %s", b, t.Title)
			} else {
				tracks[i].Label = fmt.Sprintf("%s · %s #%d", b, strings.ToUpper(t.Codec), seen[b])
			}
		} else {
			tracks[i].Label = b
		}
	}
}

func cleanHLSAttr(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == '"' || r == '\\' || r == ',' {
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// ProbeMedia inspects video and all audio tracks (up to MaxAudioTracks) of a
// host-approved movie file. Returns needsCompat=true when single-track audio
// transcoding is required OR when a multi-track H.264 file can use shared-video
// multi-audio HLS.
func (e *Engine) ProbeMedia(ctx context.Context, sourcePath string) (info ProbeInfo, needsCompat bool, err error) {
	if e == nil {
		return ProbeInfo{}, false, ErrUnavailable
	}
	e.mu.Lock()
	closed := e.closed
	e.mu.Unlock()
	if closed {
		return ProbeInfo{}, false, ErrUnavailable
	}
	if !regularFile(sourcePath) {
		return ProbeInfo{}, false, errors.New("Movie file unavailable.")
	}
	baseCtx := ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	mergedCtx, mergedCancel := mergeCancel(baseCtx, e.rootCtx)
	defer mergedCancel()
	pctx, cancel := context.WithTimeout(mergedCtx, probeTimeout)
	defer cancel()
	cmd := exec.CommandContext(pctx, e.ffprobe,
		"-v", "error",
		"-protocol_whitelist", "file",
		"-show_entries", "format=duration,bit_rate,start_time:stream=index,codec_type,codec_name,channels,sample_rate,start_time,bit_rate:stream_disposition=default:stream_tags=language,language_ietf,title,LANGUAGE,LANGUAGE_IETF,TITLE",
		"-of", "json",
		sourcePath,
	)
	hideWindow(cmd)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return ProbeInfo{}, false, errors.New("Could not inspect audio streams.")
	}
	e.job.attach(cmd)
	if err := cmd.Wait(); err != nil {
		return ProbeInfo{}, false, errors.New("Could not inspect audio streams.")
	}
	var parsed struct {
		Format struct {
			Duration  string `json:"duration"`
			BitRate   string `json:"bit_rate"`
			StartTime string `json:"start_time"`
		} `json:"format"`
		Streams []struct {
			Index       int               `json:"index"`
			CodecType   string            `json:"codec_type"`
			CodecName   string            `json:"codec_name"`
			Channels    int               `json:"channels"`
			SampleRate  string            `json:"sample_rate"`
			StartTime   string            `json:"start_time"`
			BitRate     string            `json:"bit_rate"`
			Disposition map[string]int    `json:"disposition"`
			Tags        map[string]string `json:"tags"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		return ProbeInfo{}, false, errors.New("Invalid media probe output.")
	}
	info = ProbeInfo{AudioIndex: -1}
	if d, perr := strconv.ParseFloat(parsed.Format.Duration, 64); perr == nil && d > 0 && !math.IsNaN(d) && !math.IsInf(d, 0) {
		info.Duration = d
	}
	if br, perr := strconv.ParseFloat(parsed.Format.BitRate, 64); perr == nil && br > 0 && !math.IsNaN(br) && !math.IsInf(br, 0) {
		info.BitrateBps = br
	}
	if st, perr := strconv.ParseFloat(parsed.Format.StartTime, 64); perr == nil && !math.IsNaN(st) && !math.IsInf(st, 0) {
		info.FormatStartTime = st
	}
	audioOrd := 0
	var allAudio []AudioTrack
	for _, st := range parsed.Streams {
		switch st.CodecType {
		case "video":
			if info.VideoCodec == "" {
				info.VideoCodec = strings.ToLower(st.CodecName)
			}
		case "audio":
			codec := strings.ToLower(strings.TrimSpace(st.CodecName))
			sr, _ := strconv.Atoi(st.SampleRate)
			startT, _ := strconv.ParseFloat(st.StartTime, 64)
			if math.IsNaN(startT) || math.IsInf(startT, 0) {
				startT = 0
			}
			isDef := st.Disposition["default"] == 1
			langRaw := lookupTagCI(st.Tags, "language_ietf", "language")
			lang := cleanTag(langRaw, 16)
			title := cleanTag(lookupTagCI(st.Tags, "title"), 64)
			tr := AudioTrack{
				ID:         fmt.Sprintf("a%d", len(allAudio)),
				Index:      audioOrd,
				StreamIdx:  st.Index,
				Codec:      codec,
				Language:   lang,
				Title:      title,
				Default:    isDef,
				Channels:   st.Channels,
				SampleRate: sr,
				StartTime:  startT,
				Compatible: codec == "aac" && st.Channels > 0 && st.Channels <= 2 && sr == 48000,
			}
			if SupportedMultiAudioCodec(codec) && len(allAudio) < MaxAudioTracks {
				allAudio = append(allAudio, tr)
			}
			if info.AudioIndex < 0 && SupportedAudioCodecs[codec] {
				info.AudioIndex = audioOrd
				info.AudioCodec = codec
				info.AudioChannels = st.Channels
			}
			audioOrd++
		}
	}
	buildAudioLabels(allAudio)
	defaultIdx := 0
	for i, tr := range allAudio {
		if tr.Default {
			defaultIdx = i
			break
		}
	}
	info.AudioTracks = allAudio
	info.DefaultAudio = defaultIdx
	if info.VideoCodec == "h264" && len(allAudio) >= 2 {
		info.MultiAudio = true
		return info, true, nil
	}
	if info.VideoCodec == "h264" && info.AudioIndex >= 0 {
		return info, true, nil
	}
	return info, false, nil
}

// renderMasterPlaylist builds the HLS master playlist dynamically from discovered tracks
// and the room's active Media Permissions policy. When allowAudio is false, only the
// room's default audio rendition is advertised.
func renderMasterPlaylist(tracks []AudioTrack, defaultIdx int, allowAudio bool, bitrateBps float64) ManifestSnapshot {
	if len(tracks) == 0 {
		return ManifestSnapshot{}
	}
	if defaultIdx < 0 || defaultIdx >= len(tracks) {
		defaultIdx = 0
	}
	bw := int64(bitrateBps)
	if bw < 500_000 {
		bw = 2_500_000
	}
	var sb strings.Builder
	sb.WriteString("#EXTM3U\n")
	sb.WriteString("#EXT-X-VERSION:7\n")
	sb.WriteString("#EXT-X-INDEPENDENT-SEGMENTS\n")
	for i, t := range tracks {
		if !allowAudio && i != defaultIdx {
			continue
		}
		isDef := "NO"
		if i == defaultIdx {
			isDef = "YES"
		}
		name := cleanHLSAttr(t.Label)
		if name == "" {
			name = fmt.Sprintf("Track %d", i+1)
		}
		lang := cleanHLSAttr(t.Language)
		if lang == "" {
			lang = "und"
		}
		fmt.Fprintf(&sb, "#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID=\"audio\",NAME=\"%s\",LANGUAGE=\"%s\",DEFAULT=%s,AUTOSELECT=%s,URI=\"a%d.m3u8\"\n",
			name, lang, isDef, isDef, i)
	}
	fmt.Fprintf(&sb, "#EXT-X-STREAM-INF:BANDWIDTH=%d,AUDIO=\"audio\"\n", bw)
	sb.WriteString("video.m3u8\n")
	return ManifestSnapshot{Body: []byte(sb.String())}
}

// HasMultiAudioHint reports whether container metadata declares at least two audio tracks.
func HasMultiAudioHint(tracks []string) bool {
	count := 0
	for _, t := range tracks {
		if strings.HasPrefix(t, "A_") {
			count++
			if count >= 2 {
				return true
			}
		}
	}
	return false
}

func parseSegNumberAny(name string, prefix string, fallback uint64) uint64 {
	if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".m4s") {
		return fallback
	}
	numStr := strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".m4s")
	if n, err := strconv.ParseUint(numStr, 10, 64); err == nil {
		return n
	}
	return fallback
}

func parseBatchPlaylistPrefix(path string, segPrefix string) (segs []parsedSeg, ended bool) {
	data, err := osReadFileSmall(path)
	if err != nil {
		return nil, false
	}
	var curDur float64
	for _, line := range strings.Split(string(data), "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "#EXTINF:") {
			raw := strings.TrimPrefix(t, "#EXTINF:")
			if comma := strings.IndexByte(raw, ','); comma >= 0 {
				raw = raw[:comma]
			}
			if d, perr := strconv.ParseFloat(strings.TrimSpace(raw), 64); perr == nil && d > 0 {
				curDur = d
			}
		} else if t == "#EXT-X-ENDLIST" {
			ended = true
		} else if curDur > 0 && AssetPattern.MatchString(t) && strings.HasPrefix(t, segPrefix) {
			segs = append(segs, parsedSeg{name: t, duration: curDur})
			curDur = 0
		}
	}
	return segs, ended
}

func osOpenRegular(path string) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || isReparsePoint(path) {
		return nil, errors.New("not a regular file")
	}
	return os.Open(path)
}

func osReadFileSmall(path string) ([]byte, error) {
	f, err := osOpenRegular(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, 4*1024*1024))
}
