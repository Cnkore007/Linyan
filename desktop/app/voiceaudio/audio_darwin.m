//go:build darwin && cgo

#import <AppKit/AppKit.h>
#import <AVFoundation/AVFoundation.h>
#include <math.h>
#include <stdint.h>
#include <stdbool.h>
#include <stdlib.h>
#include <string.h>

// All control-plane state belongs to the AppKit main thread. The input tap
// only receives the current capture buffer and holds its lock while writing.
static const int SampleRate = 16000;
static const int CaptureLimit = 30;
static const size_t SampleLimit = 30 * 16000;
static const size_t StreamCapacity = 16000 * 2;
static uint64_t epoch = 1;
static uint64_t captureToken;
static uint64_t playbackToken;
static uint64_t expiredToken;
static dispatch_source_t accessTimer;
static BOOL continuousCapture;
static BOOL duplexCapture;
static AVAudioPlayerNode *duplexPlayer;
static BOOL duplexPlaying;
static uint64_t duplexPlaybackID;
static BOOL sessionInactive;
static BOOL sleeping;
static BOOL screenLocked;
static AVAudioEngine *captureEngine;
static AVAudioInputNode *captureInput;
static AVAudioEngine *playbackEngine;
static AVAudioPlayerNode *player;
static AVAudioPCMBuffer *playbackBuffer;
static BOOL tapInstalled;

static void ClearSamples(void *data, size_t size) {
    memset_s(data, size, 0, size);
}

@interface LinyanCaptureBuffer : NSObject {
@public
    float *samples;
    uint64_t *captureTimes;
    uint64_t *referenceTimes;
    float *reference;
    size_t count;
    size_t read;
    size_t capacity;
    BOOL closed;
}
@end

@implementation LinyanCaptureBuffer
- (void)dealloc {
    free(captureTimes);
    free(referenceTimes);
    if (reference != NULL) {
        ClearSamples(reference, capacity * sizeof(float));
        free(reference);
    }
    if (samples != NULL) {
        ClearSamples(samples, capacity * sizeof(float));
        free(samples);
    }
}
@end

static LinyanCaptureBuffer *captureBuffer;

static void OnMain(dispatch_block_t block) {
    if ([NSThread isMainThread]) {
        block();
    } else {
        dispatch_sync(dispatch_get_main_queue(), block);
    }
}

static void StopInput(void) {
    if (accessTimer != nil) {
        dispatch_source_cancel(accessTimer);
        accessTimer = nil;
    }
    continuousCapture = NO;
    duplexCapture = NO;
    duplexPlaying = NO;
    ++duplexPlaybackID;
    LinyanCaptureBuffer *buffer = captureBuffer;
    if (buffer != nil) {
        @synchronized (buffer) {
            buffer->closed = YES;
        }
    }
    [captureEngine stop];
    if (tapInstalled) {
        [captureInput removeTapOnBus:0];
        tapInstalled = NO;
    }
    if (duplexPlayer != nil) {
        [duplexPlayer stop];
        [duplexPlayer removeTapOnBus:0];
        duplexPlayer = nil;
    }
    captureInput = nil;
    captureEngine = nil;
    captureBuffer = nil;
    captureToken = 0;
}

static void StopOutput(void) {
    playbackToken = 0;
    player.volume = 0;
    [player stop];
    [playbackEngine stop];
    if (playbackBuffer != nil) {
        ClearSamples(playbackBuffer.floatChannelData[0], playbackBuffer.frameLength * sizeof(float));
    }
    playbackBuffer = nil;
    player = nil;
    playbackEngine = nil;
}

static void InvalidateAudio(void) {
    ++epoch;
    StopInput();
    StopOutput();
}

static BOOL WindowAllowsAudio(void) {
    return !sessionInactive && !sleeping && !screenLocked && NSApp.isActive && NSApp.keyWindow.isVisible;
}

static BOOL CaptureAllowsAudio(void) {
    return duplexCapture ? !sessionInactive && !sleeping && !screenLocked : WindowAllowsAudio();
}

static uint64_t AudioSampleTime(AVAudioTime *time) {
    return time.hostTimeValid ? (uint64_t)llround([AVAudioTime secondsForHostTime:time.hostTime] * SampleRate) : 0;
}

static BOOL MicrophoneAuthorized(void) {
    if (@available(macOS 10.14, *)) {
        return [AVCaptureDevice authorizationStatusForMediaType:AVMediaTypeAudio] == AVAuthorizationStatusAuthorized;
    }
    return NO;
}

int LinyanVoiceMicrophoneState(void) {
    __block int state = 3;
    OnMain(^{
        if ([AVCaptureDevice defaultDeviceWithMediaType:AVMediaTypeAudio] == nil) {
            state = 0;
            return;
        }
        if (@available(macOS 10.14, *)) {
            AVAuthorizationStatus authorization = [AVCaptureDevice authorizationStatusForMediaType:AVMediaTypeAudio];
            if (authorization == AVAuthorizationStatusNotDetermined) {
                state = 2;
            } else if (authorization == AVAuthorizationStatusAuthorized) {
                state = 1;
            }
        }
    });
    return state;
}

static void WatchMicrophoneAccess(uint64_t token) {
    dispatch_source_t timer = dispatch_source_create(DISPATCH_SOURCE_TYPE_TIMER, 0, 0, dispatch_get_main_queue());
    if (timer == nil) {
        InvalidateAudio();
        return;
    }
    accessTimer = timer;
    dispatch_source_set_timer(timer, dispatch_time(DISPATCH_TIME_NOW, 200 * NSEC_PER_MSEC), 200 * NSEC_PER_MSEC, 25 * NSEC_PER_MSEC);
    dispatch_source_set_event_handler(timer, ^{
        if (captureToken == token && (!CaptureAllowsAudio() || !MicrophoneAuthorized() ||
            [AVCaptureDevice defaultDeviceWithMediaType:AVMediaTypeAudio] == nil)) {
            InvalidateAudio();
        }
    });
    dispatch_resume(timer);
}

static void ObserveLifecycle(void) {
    static dispatch_once_t once;
    dispatch_once(&once, ^{
        NSNotificationCenter *app = [NSNotificationCenter defaultCenter];
        for (NSNotificationName name in @[NSApplicationDidResignActiveNotification, NSWindowDidResignKeyNotification]) {
            [app addObserverForName:name object:nil queue:[NSOperationQueue mainQueue]
                        usingBlock:^(__unused NSNotification *note) { if (!duplexCapture) InvalidateAudio(); }];
        }
        for (NSNotificationName name in @[NSApplicationDidHideNotification,
                                          NSWindowDidMiniaturizeNotification,
                                          NSApplicationWillTerminateNotification]) {
            [app addObserverForName:name object:nil queue:[NSOperationQueue mainQueue]
                        usingBlock:^(__unused NSNotification *note) { InvalidateAudio(); }];
        }
        [app addObserverForName:AVAudioEngineConfigurationChangeNotification object:nil
                         queue:nil usingBlock:^(NSNotification *note) {
            // AVAudioEngine posts this on an internal thread. Stop only after
            // notification delivery returns so teardown cannot wait on itself.
            dispatch_async(dispatch_get_main_queue(), ^{
                if (note.object == captureEngine && duplexCapture && captureEngine.isRunning) {
                    // Setting up voice processing also posts a configuration change.
                    // Keep the session if the engine is still running.
                    return;
                }
                if (note.object == captureEngine || note.object == playbackEngine) {
                    InvalidateAudio();
                }
            });
        }];
        // A lock can leave the app window key until the login screen takes
        // over. Close audio on the loginwindow notification as well.
        NSDistributedNotificationCenter *login = [NSDistributedNotificationCenter defaultCenter];
        [login addObserverForName:@"com.apple.screenIsLocked" object:nil queue:[NSOperationQueue mainQueue]
                       usingBlock:^(__unused NSNotification *note) {
            screenLocked = YES;
            InvalidateAudio();
        }];
        [login addObserverForName:@"com.apple.screenIsUnlocked" object:nil queue:[NSOperationQueue mainQueue]
                       usingBlock:^(__unused NSNotification *note) {
            screenLocked = NO;
        }];
        NSNotificationCenter *workspace = [NSWorkspace sharedWorkspace].notificationCenter;
        [workspace addObserverForName:NSWorkspaceSessionDidResignActiveNotification object:nil
                               queue:[NSOperationQueue mainQueue] usingBlock:^(__unused NSNotification *note) {
            sessionInactive = YES;
            InvalidateAudio();
        }];
        [workspace addObserverForName:NSWorkspaceSessionDidBecomeActiveNotification object:nil
                               queue:[NSOperationQueue mainQueue] usingBlock:^(__unused NSNotification *note) {
            sessionInactive = NO;
        }];
        [workspace addObserverForName:NSWorkspaceWillSleepNotification object:nil
                               queue:[NSOperationQueue mainQueue] usingBlock:^(__unused NSNotification *note) {
            sleeping = YES;
            InvalidateAudio();
        }];
        [workspace addObserverForName:NSWorkspaceScreensDidSleepNotification object:nil
                               queue:[NSOperationQueue mainQueue] usingBlock:^(__unused NSNotification *note) {
            InvalidateAudio();
        }];
        [workspace addObserverForName:NSWorkspaceDidWakeNotification object:nil
                               queue:[NSOperationQueue mainQueue] usingBlock:^(__unused NSNotification *note) {
            sleeping = NO;
        }];
    });
}

uint64_t LinyanVoiceEpoch(void) {
    __block uint64_t result;
    OnMain(^{
        ObserveLifecycle();
        result = epoch;
    });
    return result;
}

int LinyanVoiceStartMode(uint64_t token, uint64_t expectedEpoch, bool continuous, bool duplex) {
    __block int result = 0;
    OnMain(^{
        ObserveLifecycle();
        if (expectedEpoch != epoch || !WindowAllowsAudio() || duplexCapture) {
            result = 1;
            return;
        }
        if ([AVCaptureDevice defaultDeviceWithMediaType:AVMediaTypeAudio] == nil) {
            result = 2;
            return;
        }
        if (![[NSBundle mainBundle] objectForInfoDictionaryKey:@"NSMicrophoneUsageDescription"]) {
            result = 3;
            return;
        }
        if (@available(macOS 10.14, *)) {
            AVAuthorizationStatus authorization = [AVCaptureDevice authorizationStatusForMediaType:AVMediaTypeAudio];
            if (authorization == AVAuthorizationStatusNotDetermined) {
                // Request only. A new press is necessary even when access is granted.
                [AVCaptureDevice requestAccessForMediaType:AVMediaTypeAudio completionHandler:^(__unused BOOL granted) {}];
                result = 4;
                return;
            }
            if (authorization != AVAuthorizationStatusAuthorized) {
                result = 5;
                return;
            }
        } else {
            result = 3;
            return;
        }
        @try {
            StopInput();
            captureEngine = [[AVAudioEngine alloc] init];
            AVAudioInputNode *input = captureEngine.inputNode;
            captureInput = input;
            if (duplex) {
                StopOutput();
                if (@available(macOS 10.15, *)) {
                    if (![input setVoiceProcessingEnabled:YES error:nil]) {
                        StopInput();
                        result = 6;
                        return;
                    }
                } else {
                    StopInput();
                    result = 6;
                    return;
                }
            }
            AVAudioFormat *source = [input outputFormatForBus:0];
            if (source.sampleRate <= 0 || source.channelCount == 0) {
                StopInput();
                result = 2;
                return;
            }
            AVAudioFormat *target = [[AVAudioFormat alloc] initStandardFormatWithSampleRate:SampleRate channels:1];
            AVAudioConverter *converter = [[AVAudioConverter alloc] initFromFormat:source toFormat:target];
            LinyanCaptureBuffer *buffer = [[LinyanCaptureBuffer alloc] init];
            buffer->capacity = continuous ? StreamCapacity : SampleLimit;
            buffer->samples = calloc(buffer->capacity, sizeof(float));
            if (converter == nil || buffer->samples == NULL) {
                StopInput();
                result = 6;
                return;
            }
            if (duplex) {
                buffer->captureTimes = calloc(buffer->capacity, sizeof(uint64_t));
                buffer->referenceTimes = calloc(buffer->capacity, sizeof(uint64_t));
                buffer->reference = calloc(buffer->capacity, sizeof(float));
                if (!buffer->captureTimes || !buffer->referenceTimes || !buffer->reference) {
                    StopInput();
                    result = 6;
                    return;
                }
                AVAudioPlayerNode *voicePlayer = [[AVAudioPlayerNode alloc] init];
                [captureEngine attachNode:voicePlayer];
                AVAudioMixerNode *mixer = captureEngine.mainMixerNode;
                // VoiceProcessingIO requires matching client formats on its input
                // and output. The mixer converts the model's 16 kHz mono PCM.
                [captureEngine connect:mixer to:captureEngine.outputNode format:source];
                [captureEngine connect:voicePlayer to:mixer format:target];
                [voicePlayer installTapOnBus:0 bufferSize:640 format:target block:^(AVAudioPCMBuffer *chunk, AVAudioTime *when) {
                    uint64_t start = AudioSampleTime(when);
                    if (!start) return;
                    @synchronized (buffer) {
                        if (buffer->closed) return;
                        for (size_t i = 0; i < chunk.frameLength; ++i) {
                            size_t slot = (start + i) % buffer->capacity;
                            buffer->reference[slot] = chunk.floatChannelData[0][i];
                            buffer->referenceTimes[slot] = start + i;
                        }
                    }
                }];
                duplexPlayer = voicePlayer;
            }
            captureBuffer = buffer;
            [input installTapOnBus:0 bufferSize:1024 format:source block:^(AVAudioPCMBuffer *chunk, AVAudioTime *when) {
                @autoreleasepool {
                    @synchronized (buffer) {
                        if (buffer->closed || (!continuous && buffer->count == buffer->capacity)) {
                            return;
                        }
                        AVAudioFrameCount capacity = (AVAudioFrameCount)ceil(chunk.frameLength * target.sampleRate / source.sampleRate) + 32;
                        AVAudioPCMBuffer *converted = [[AVAudioPCMBuffer alloc] initWithPCMFormat:target frameCapacity:capacity];
                        __block BOOL supplied = NO;
                        AVAudioConverterOutputStatus status = [converter convertToBuffer:converted error:nil
                            withInputFromBlock:^AVAudioBuffer *(__unused AVAudioPacketCount packets, AVAudioConverterInputStatus *inputStatus) {
                            *inputStatus = supplied ? AVAudioConverterInputStatus_NoDataNow : AVAudioConverterInputStatus_HaveData;
                            if (supplied) {
                                return nil;
                            }
                            supplied = YES;
                            return chunk;
                        }];
                        if (status == AVAudioConverterOutputStatus_Error || converted.frameLength == 0) {
                            return;
                        }
                        const float *input = converted.floatChannelData[0];
                        if (continuous) {
                            size_t length = MIN(converted.frameLength, buffer->capacity);
                            size_t offset = buffer->count % buffer->capacity;
                            size_t first = MIN(length, buffer->capacity - offset);
                            memcpy(buffer->samples + offset, input, first * sizeof(float));
                            memcpy(buffer->samples, input + first, (length - first) * sizeof(float));
                            if (duplex) {
                                uint64_t start = AudioSampleTime(when);
                                for (size_t i = 0; i < length; ++i) {
                                    buffer->captureTimes[(offset + i) % buffer->capacity] = start ? start + i : 0;
                                }
                            }
                            buffer->count += length;
                        } else {
                            size_t length = MIN(converted.frameLength, buffer->capacity - buffer->count);
                            memcpy(buffer->samples + buffer->count, input, length * sizeof(float));
                            buffer->count += length;
                        }
                        ClearSamples(converted.floatChannelData[0], converted.frameLength * sizeof(float));
                    }
                }
            }];
            tapInstalled = YES;
            NSError *startError = nil;
            if (![captureEngine startAndReturnError:&startError]) {
                NSLog(@"Linyan capture engine did not start (%@ %ld)", startError.domain, (long)startError.code);
                StopInput();
                result = 6;
                return;
            }
            captureToken = token;
            continuousCapture = continuous;
            duplexCapture = duplex;
            WatchMicrophoneAccess(token);
            if (captureToken != token) {
                result = 6;
                return;
            }
            if (!continuous) {
                dispatch_after(dispatch_time(DISPATCH_TIME_NOW, (int64_t)CaptureLimit * NSEC_PER_SEC), dispatch_get_main_queue(), ^{
                    if (captureToken == token) {
                        expiredToken = token;
                        StopInput();
                    }
                });
            }
        } @catch (__unused NSException *failure) {
            StopInput();
            result = 6;
        }
    });
    return result;
}

int LinyanVoiceStart(uint64_t token, uint64_t expectedEpoch) {
    return LinyanVoiceStartMode(token, expectedEpoch, false, false);
}

int LinyanVoiceReadStream(uint64_t token, float *output, float *reference, size_t capacity) {
    __block int result = -1;
    OnMain(^{
        if (captureToken != token || !continuousCapture || (reference != NULL) != duplexCapture || !CaptureAllowsAudio() || !MicrophoneAuthorized()) {
            return;
        }
        LinyanCaptureBuffer *buffer = captureBuffer;
        @synchronized (buffer) {
            size_t available = buffer->count - buffer->read;
            if (available > buffer->capacity) {
                // A stalled consumer must not decode a truncated command.
                return;
            }
            size_t length = MIN(available, capacity);
            size_t offset = buffer->read % buffer->capacity;
            size_t first = MIN(length, buffer->capacity - offset);
            memcpy(output, buffer->samples + offset, first * sizeof(float));
            memcpy(output + first, buffer->samples, (length - first) * sizeof(float));
            ClearSamples(buffer->samples + offset, first * sizeof(float));
            ClearSamples(buffer->samples, (length - first) * sizeof(float));
            if (reference) {
                for (size_t i = 0; i < length; ++i) {
                    uint64_t time = buffer->captureTimes[(offset + i) % buffer->capacity];
                    size_t slot = time % buffer->capacity;
                    reference[i] = time && buffer->referenceTimes[slot] == time ? buffer->reference[slot] : 0;
                }
            }
            buffer->read += length;
            result = (int)length;
        }
    });
    return result;
}

int LinyanVoiceFinish(uint64_t token, uint64_t expectedEpoch, float **samples, size_t *count) {
    __block int result = 0;
    OnMain(^{
        if (captureToken != token || continuousCapture || expectedEpoch != epoch || !WindowAllowsAudio() || !MicrophoneAuthorized()) {
            result = expiredToken == token ? 2 : 1;
            return;
        }
        LinyanCaptureBuffer *buffer = captureBuffer;
        StopInput();
        *samples = buffer->samples;
        *count = buffer->count;
        buffer->samples = NULL;
    });
    return result;
}

void LinyanVoiceFreeSamples(float *samples) {
    if (samples != NULL) {
        ClearSamples(samples, SampleLimit * sizeof(float));
        free(samples);
    }
}

void LinyanVoiceCancel(uint64_t token) {
    OnMain(^{
        if (captureToken == token) {
            StopInput();
        }
    });
}

bool LinyanVoiceIsCapturing(uint64_t token) {
    __block BOOL active;
    OnMain(^{ active = captureToken == token; });
    return active;
}

int LinyanVoicePlay(uint64_t token, uint64_t expectedEpoch, const float *samples, int count, int rate) {
    __block int result = 0;
    OnMain(^{
        if (expectedEpoch != epoch || !WindowAllowsAudio() || (captureToken != 0 && (!continuousCapture || duplexCapture))) {
            result = 1;
            return;
        }
        @try {
            StopOutput();
            AVAudioFormat *format = [[AVAudioFormat alloc] initStandardFormatWithSampleRate:rate channels:1];
            playbackBuffer = [[AVAudioPCMBuffer alloc] initWithPCMFormat:format frameCapacity:(AVAudioFrameCount)count];
            if (playbackBuffer == nil) {
                result = 2;
                return;
            }
            playbackBuffer.frameLength = (AVAudioFrameCount)count;
            memcpy(playbackBuffer.floatChannelData[0], samples, count * sizeof(float));
            playbackEngine = [[AVAudioEngine alloc] init];
            player = [[AVAudioPlayerNode alloc] init];
            [playbackEngine attachNode:player];
            [playbackEngine connect:player to:playbackEngine.mainMixerNode format:format];
            if (![playbackEngine startAndReturnError:nil]) {
                StopOutput();
                result = 2;
                return;
            }
            playbackToken = token;
            [player scheduleBuffer:playbackBuffer completionCallbackType:AVAudioPlayerNodeCompletionDataPlayedBack
                 completionHandler:^(__unused AVAudioPlayerNodeCompletionCallbackType callbackType) {
                dispatch_async(dispatch_get_main_queue(), ^{
                    if (playbackToken == token) {
                        StopOutput();
                    }
                });
            }];
            [player play];
        } @catch (__unused NSException *failure) {
            StopOutput();
            result = 2;
        }
    });
    return result;
}

bool LinyanVoiceIsPlaying(uint64_t token) {
    __block BOOL active;
    OnMain(^{ active = playbackToken == token && playbackEngine.isRunning && player.isPlaying; });
    return active;
}

void LinyanVoiceStopPlayback(void) {
    OnMain(^{ StopOutput(); });
}

int LinyanVoiceDuplexPlayback(uint64_t token, const float *samples, int count) {
    __block int result = -1;
    OnMain(^{
        if (captureToken != token || !duplexCapture || !CaptureAllowsAudio() || !MicrophoneAuthorized()) return;
        if (samples == NULL) {
            result = duplexPlaying ? 1 : 0;
            return;
        }
        if (duplexPlaying) return;
        AVAudioPCMBuffer *chunk = [[AVAudioPCMBuffer alloc] initWithPCMFormat:[duplexPlayer outputFormatForBus:0]
                                                               frameCapacity:(AVAudioFrameCount)count];
        if (!chunk) return;
        chunk.frameLength = (AVAudioFrameCount)count;
        memcpy(chunk.floatChannelData[0], samples, count * sizeof(float));
        uint64_t id = ++duplexPlaybackID;
        duplexPlaying = YES;
        [duplexPlayer scheduleBuffer:chunk completionCallbackType:AVAudioPlayerNodeCompletionDataPlayedBack
                  completionHandler:^(__unused AVAudioPlayerNodeCompletionCallbackType type) {
            dispatch_async(dispatch_get_main_queue(), ^{
                if (duplexPlaybackID == id) duplexPlaying = NO;
            });
        }];
        if (!duplexPlayer.isPlaying) [duplexPlayer play];
        result = 0;
    });
    return result;
}

void LinyanVoiceDuplexSilence(uint64_t token) {
    OnMain(^{
        if (captureToken != token || !duplexCapture) return;
        ++duplexPlaybackID;
        duplexPlaying = NO;
        [duplexPlayer stop];
    });
}
