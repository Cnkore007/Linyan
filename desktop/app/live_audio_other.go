//go:build !darwin || !cgo

package main

import "errors"

func startLiveAudio(uint64) error                             { return errors.New("当前系统不支持实时收音。") }
func readLiveAudio(uint64, []float32, []float32) (int, error) { return 0, startLiveAudio(0) }
func playLiveAudio(uint64, []float32) error                   { return startLiveAudio(0) }
func liveAudioPlaying(uint64) bool                            { return false }
func silenceLiveAudio(uint64)                                 {}
func closeLiveAudio(uint64)                                   {}
