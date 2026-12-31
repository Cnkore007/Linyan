//go:build darwin && cgo

package main

import "github.com/Cnkore007/Linyan/desktop/app/voiceaudio"

var startLiveAudio = voiceaudio.StartDuplex
var readLiveAudio = voiceaudio.ReadDuplex
var playLiveAudio = voiceaudio.PlayDuplex
var liveAudioPlaying = voiceaudio.DuplexPlaying
var silenceLiveAudio = voiceaudio.SilenceDuplex
var closeLiveAudio = voiceaudio.Cancel
