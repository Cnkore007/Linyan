//go:build darwin && cgo

package voiceaudio

/*
#cgo CFLAGS: -fobjc-arc
#cgo LDFLAGS: -framework AppKit -framework AVFoundation
#include <stdbool.h>
#include <stdint.h>
#include <stddef.h>
uint64_t LinyanVoiceEpoch(void);
int LinyanVoiceMicrophoneState(void);
int LinyanVoiceStartMode(uint64_t token, uint64_t expectedEpoch, bool continuous, bool duplex);
int LinyanVoiceReadStream(uint64_t token, float *output, float *reference, size_t capacity);
int LinyanVoiceDuplexPlayback(uint64_t token, const float *samples, int count);
void LinyanVoiceDuplexSilence(uint64_t token);
int LinyanVoiceFinish(uint64_t token, uint64_t expectedEpoch, float **samples, size_t *count);
void LinyanVoiceFreeSamples(float *samples);
void LinyanVoiceCancel(uint64_t token);
bool LinyanVoiceIsCapturing(uint64_t token);
int LinyanVoicePlay(uint64_t token, uint64_t expectedEpoch, const float *samples, int count, int rate);
bool LinyanVoiceIsPlaying(uint64_t token);
void LinyanVoiceStopPlayback(void);
*/
import "C"

import (
	"errors"
	"slices"
	"unsafe"
)

func Epoch() uint64 { return uint64(C.LinyanVoiceEpoch()) }

func MicrophoneState() string {
	switch C.LinyanVoiceMicrophoneState() {
	case 1:
		return "available"
	case 2:
		return "permission_required"
	case 3:
		return "permission_denied"
	default:
		return "device_missing"
	}
}

func Start(token, epoch uint64) error { return start(token, epoch, false, false) }

func StartContinuous(token, epoch uint64) error { return start(token, epoch, true, false) }

func start(token, epoch uint64, continuous, duplex bool) error {
	switch C.LinyanVoiceStartMode(C.uint64_t(token), C.uint64_t(epoch), C.bool(continuous), C.bool(duplex)) {
	case 0:
		return nil
	case 1:
		return errors.New("请先切回灵衍窗口，再按住说话。")
	case 2:
		return errors.New("找不到可用的麦克风。")
	case 3:
		return errors.New("请使用已配置麦克风用途说明的灵衍应用。")
	case 4:
		if duplex {
			return errors.New("请允许麦克风访问，然后重新开启实时语音。")
		}
		return errors.New("请允许麦克风访问，再重新按住说话。")
	case 5:
		return errors.New("麦克风权限未开启，请在系统设置中检查灵衍的访问权限。")
	default:
		return errors.New("无法开启麦克风，请检查输入设备。")
	}
}

func ReadContinuous(token uint64, output []float32) (int, error) {
	if len(output) == 0 {
		return 0, nil
	}
	read := int(C.LinyanVoiceReadStream(C.uint64_t(token), (*C.float)(unsafe.Pointer(&output[0])), nil, C.size_t(len(output))))
	if read < 0 {
		return 0, errors.New("连续收音已停止，请重新开启。")
	}
	return read, nil
}

func Finish(token, epoch uint64) ([]float32, error) {
	var data *C.float
	var length C.size_t
	switch C.LinyanVoiceFinish(C.uint64_t(token), C.uint64_t(epoch), &data, &length) {
	case 0:
		defer C.LinyanVoiceFreeSamples(data)
		return slices.Clone(unsafe.Slice((*float32)(unsafe.Pointer(data)), int(length))), nil
	case 2:
		return nil, errors.New("录音已到 30 秒上限，请分段重试。")
	default:
		return nil, errors.New("录音已结束，请重新按住说话。")
	}
}

func Cancel(token uint64)           { C.LinyanVoiceCancel(C.uint64_t(token)) }
func IsCapturing(token uint64) bool { return bool(C.LinyanVoiceIsCapturing(C.uint64_t(token))) }

func Play(token, epoch uint64, samples []float32, rate int) error {
	if len(samples) == 0 || rate < 8000 || rate > 48000 || len(samples) > 15*rate {
		return errors.New("暂时无法生成语音反馈。")
	}
	switch C.LinyanVoicePlay(C.uint64_t(token), C.uint64_t(epoch), (*C.float)(unsafe.Pointer(&samples[0])), C.int(len(samples)), C.int(rate)) {
	case 0:
		return nil
	case 1:
		return errors.New("请先切回灵衍窗口，再播放语音反馈。")
	default:
		return errors.New("暂时无法播放语音反馈。")
	}
}

func IsPlaying(token uint64) bool { return bool(C.LinyanVoiceIsPlaying(C.uint64_t(token))) }
func StopPlayback()               { C.LinyanVoiceStopPlayback() }

func StartDuplex(token uint64) error {
	return start(token, Epoch(), true, true)
}

func ReadDuplex(token uint64, capture, reference []float32) (int, error) {
	if len(capture) == 0 || len(capture) != len(reference) {
		return 0, errors.New("无效的实时语音缓冲区。")
	}
	n := int(C.LinyanVoiceReadStream(C.uint64_t(token), (*C.float)(unsafe.Pointer(&capture[0])), (*C.float)(unsafe.Pointer(&reference[0])), C.size_t(len(capture))))
	if n < 0 {
		return 0, errors.New("实时收音已停止。")
	}
	return n, nil
}

func PlayDuplex(token uint64, samples []float32) error {
	if len(samples) == 0 || len(samples) > 30*16000 || C.LinyanVoiceDuplexPlayback(C.uint64_t(token), (*C.float)(unsafe.Pointer(&samples[0])), C.int(len(samples))) != 0 {
		return errors.New("实时语音播放已停止。")
	}
	return nil
}

func DuplexPlaying(token uint64) bool {
	return C.LinyanVoiceDuplexPlayback(C.uint64_t(token), nil, 0) == 1
}
func SilenceDuplex(token uint64) { C.LinyanVoiceDuplexSilence(C.uint64_t(token)) }
