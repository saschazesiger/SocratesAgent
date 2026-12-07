package server

import (
	"encoding/base64"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/config"
	"github.com/saschazesiger/SocratesAgent/internal/googletts"
	"github.com/saschazesiger/SocratesAgent/internal/openrouter"
)

// transcriptionHint is appended to the transcription instruction. A
// multilingual model handed German audio and an English instruction will
// cheerfully answer in English, and a transcript that translates is not a
// transcript, so the language is spelled out.
func transcriptionHint(language string) string {
	name := config.LanguageName(language)
	return " The audio is spoken in " + name + ". Write the transcript in " + name + ", never translate it."
}

// upstreamStatus turns an OpenRouter failure into the status the page should
// see. The page retries a 502 three times before it says anything, which is
// right for a gateway that hiccuped and wrong for a model that does not exist:
// the same refusal would come back three times, after three uploads of the
// same recording on a connection that has better things to do. So a refusal
// OpenRouter blames on the request is reported as one.
func upstreamStatus(err error) int {
	var routed *openrouter.StatusError
	if !errors.As(err, &routed) {
		return http.StatusBadGateway
	}
	if routed.Status >= 400 && routed.Status < 500 &&
		routed.Status != http.StatusRequestTimeout && routed.Status != http.StatusTooManyRequests {
		return http.StatusBadRequest
	}
	return http.StatusBadGateway
}

// glossaryWait is how long a finished transcript waits for the words of its
// chat's repository, once they are being read (dictation.go).
var glossaryWait = 1500 * time.Millisecond

// audioFormats are the containers the page may send. The page records Opus
// (webm, or ogg) or AAC (mp4, Safari) where the browser can, which is a tenth
// of the upload a WAV is, and a 16 kHz mono WAV where it cannot or where a
// model refused the compressed one.
var audioFormats = map[string]bool{"wav": true, "webm": true, "ogg": true, "mp4": true, "m4a": true, "mp3": true}

// handleTranscribe converts recorded audio into text: the transcription model
// chosen in the dashboard writes it down, given the vocabulary, and the
// cleanup model (dictation.go) turns that into what was meant.
//
// It answers with the text to use, the raw transcript beside it and whether
// the cleanup ran.
func (s *Server) handleTranscribe(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Audio  string `json:"audio"`  // base64, no data: prefix
		Format string `json:"format"` // see audioFormats
		// Chat is the chat open on the page, and Recent the last message
		// its agent wrote there: where the words come from (dictation.go).
		Chat   string `json:"chat"`
		Recent string `json:"recent"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if i := strings.Index(body.Audio, ","); strings.HasPrefix(body.Audio, "data:") && i > 0 {
		body.Audio = body.Audio[i+1:]
	}
	if strings.TrimSpace(body.Audio) == "" {
		writeError(w, http.StatusBadRequest, "no audio was sent")
		return
	}
	format := strings.ToLower(strings.TrimSpace(body.Format))
	if format == "" {
		format = "wav"
	}
	if !audioFormats[format] {
		writeError(w, http.StatusBadRequest, "audio in "+format+" cannot be transcribed")
		return
	}
	raw, decodeErr := base64.StdEncoding.DecodeString(body.Audio)
	if decodeErr != nil {
		writeError(w, http.StatusBadRequest, "the audio is not valid base64")
		return
	}
	// A compressed second of speech is a few kilobytes, a WAV one thirty: the
	// floor is what the page's own 0.4 seconds come to in each.
	if minimum := 600; len(raw) < minimum || (format == "wav" && len(raw) < 2000) {
		writeError(w, http.StatusBadRequest, "the recording is too short")
		return
	}

	settings := s.Settings()
	language := config.NormalizeLanguage(settings.Voice.Language)
	if strings.TrimSpace(settings.OpenRouter.APIKey) == "" {
		writeError(w, http.StatusBadRequest, "no OpenRouter API key is configured")
		return
	}
	client := openrouter.New(settings.OpenRouter.BaseURL, settings.OpenRouter.APIKey)
	prompt := strings.TrimSpace(settings.Voice.STTPrompt) + transcriptionHint(language)
	// The repository's terms are read while the audio is transcribed: the
	// transcriber gets what is known of them already, the cleanup all of it.
	chat := strings.TrimSpace(body.Chat)
	full := make(chan dictation, 1)
	go func() { full <- s.dictationFor(settings, chat, body.Recent, true) }()
	quick := s.dictationFor(settings, chat, body.Recent, false)
	text, err := client.TranscribeWith(r.Context(), openrouter.Transcription{
		Model: settings.OpenRouter.TranscribeModel, Prompt: prompt, Audio: raw,
		Format: format, Language: language, Vocabulary: strings.Join(quick.Words, ", "),
	})
	if err != nil {
		code := upstreamStatus(err)
		message := err.Error()
		if code == http.StatusBadRequest {
			message += " - open /admin and pick a transcription model"
		}
		writeError(w, code, message)
		return
	}
	text = strings.TrimSpace(text)
	// The read is bounded: a repository on a slow disk costs the cleanup its
	// repository's words, never the person their wait.
	var d dictation
	select {
	case d = <-full:
	case <-time.After(glossaryWait):
		log.Printf("dictation: the words of chat %s were not read in time; the cleanup goes without them", chat)
		d = quick
	}
	final, cleaned := cleanTranscript(r.Context(), client, settings, text, d)
	writeJSON(w, http.StatusOK, map[string]any{"text": final, "raw": text, "cleaned": cleaned})
}

// handleSpeak reads an answer out loud with Google Cloud Text-to-Speech.
// There is nothing for the page to fall back on, so a failure here is
// reported rather than swallowed: either the audio comes back or the page is
// told why not, in Google's own words where Google is the one refusing.
func (s *Server) handleSpeak(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Text string `json:"text"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	text := strings.TrimSpace(body.Text)
	if text == "" {
		writeError(w, http.StatusBadRequest, "no text was sent")
		return
	}
	// The client truncates as well. Doing it here too is what keeps the
	// browser's deadline, which grows with the length of the text it sent,
	// honest about what it is waiting for.
	text = googletts.Truncate(text)

	settings := s.Settings()
	language := config.NormalizeLanguage(settings.Voice.Language)
	client := googletts.New(settings.Voice.GoogleAPIKey)
	if !client.Configured() {
		writeError(w, http.StatusBadRequest, notConfigured)
		return
	}
	audio, err := client.Synthesize(r.Context(), text, language,
		settings.Voice.GoogleVoice(language), settings.Voice.TTSRate)
	if err != nil {
		status, message := speechFailure(err)
		writeError(w, status, message)
		return
	}
	w.Header().Set("Content-Type", googletts.ContentType)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(audio)
}

// notConfigured is the one failure that is a setup step. It names the place
// the key goes, because "not configured" without that is a dead end.
const notConfigured = "Google Cloud Text-to-Speech is not configured. " +
	"Add an API key in Admin → Voice."

// speechFailure turns a render that did not happen into a status and a
// sentence. A refusal Google blames on the request - the API not enabled, a
// voice that does not exist, a quota that ran out - is reported as a 400 with
// Google's message in it, because retrying it would fail identically and the
// message is the whole answer. Everything else is the network between here and
// Google, which is a 502.
func speechFailure(err error) (int, string) {
	if errors.Is(err, googletts.ErrNoKey) {
		return http.StatusBadRequest, notConfigured
	}
	var refusal *googletts.APIError
	if errors.As(err, &refusal) {
		if refusal.Status >= 400 && refusal.Status < 500 {
			return http.StatusBadRequest, refusal.Error()
		}
		return http.StatusBadGateway, refusal.Error()
	}
	return http.StatusBadGateway, "The answer could not be read out loud: " + err.Error()
}

// handleVoiceCheck is the dashboard's "Check key": it asks Google for the
// voice list of the stored language, which needs the same API enabled and the
// same key restriction as speaking does and renders nothing. It answers with
// the same sentence a failed render would, so the two buttons never disagree
// about what is wrong.
func (s *Server) handleVoiceCheck(w http.ResponseWriter, r *http.Request) {
	settings := s.Settings()
	client := googletts.New(settings.Voice.GoogleAPIKey)
	if !client.Configured() {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "detail": notConfigured})
		return
	}
	if err := client.CheckKey(r.Context(), settings.Voice.Language); err != nil {
		_, message := speechFailure(err)
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "detail": message})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true,
		"detail": "The key works: Google answered for " +
			googletts.LanguageCode(settings.Voice.Language) + "."})
}
