from pathlib import Path
import re
import threading

from duplexturn.nano import DuplexTurnNanoONNX
import numpy as np
import onnxruntime as ort
from scipy.signal import correlate
import sherpa_onnx as sh

import english

base = Path(__file__).resolve().parent
models = base / 'models'
matcha = models / 'matcha-icefall-zh-en'
ttm = sh.OfflineTtsMatchaModelConfig(
    acoustic_model=str(matcha / 'model-steps-3.onnx'),
    vocoder=str(models / 'vocos-16khz-univ.onnx'),
    tokens=str(matcha / 'tokens.txt'),
    lexicon=str(matcha / 'bilingual.txt'),
    data_dir=str(matcha / 'espeak-ng-data'),
)
tts = sh.OfflineTts(sh.OfflineTtsConfig(
    model=sh.OfflineTtsModelConfig(matcha=ttm, num_threads=2),
    rule_fsts=','.join(str(matcha / f'{rule}-zh.fst') for rule in ('date', 'number', 'phone')),
))
tts_lock = threading.Lock()

opts = ort.SessionOptions()
opts.intra_op_num_threads = 1
opts.inter_op_num_threads = 1
vad = ort.InferenceSession(str(models / 'silero_vad_v5.onnx'), opts,
                           providers=['CPUExecutionProvider'])
duplex = DuplexTurnNanoONNX(
    str(base / 'duplexturn_nano_v21_eou_int8.onnx'),
    str(base / 'duplexturn_nano_v21_duplex_int8.onnx'),
    num_threads=1,
)

SAMPLE_RATE = 16000
han = re.compile(r'[\u3400-\u4dbf\u4e00-\u9fff\uf900-\ufaff\U00020000-\U000323af]')
latin = re.compile(r'[A-Za-z]')
# Keep contractions, dotted versions, and multiword names together. Numerals
# without an English word are left with Mandarin's number normalizer.
english_phrase = re.compile(r"[A-Za-z0-9]+(?:[.’'/_+#@&-]+[A-Za-z0-9]+| +[A-Za-z0-9]+)*(?:\+\+|#)?")
abbreviation = re.compile(r'(?:\b[A-Za-z]|\b(?:Dr|Mr|Mrs|Ms|St|vs|etc|e\.g|i\.e))\.$', re.I)
pause_samples = dict.fromkeys('，、；,;', 1440) | dict.fromkeys('。？！.!?', 2400)


def clause_cut(text, first):
    """Return a complete, speakable prefix from a streaming text buffer."""
    for index, mark in enumerate(text):
        if index >= 2 and mark in '。！？；\n':
            return index + 1
        if mark in '，：' and index >= (7 if first else 16):
            return index + 1
        if mark not in '.?!;,:':
            continue
        # A following space distinguishes clause punctuation from versions,
        # addresses and URLs even when a delta ends immediately after a period.
        if index + 1 >= len(text) or not text[index + 1].isspace():
            continue
        if mark == '.' and abbreviation.search(text[:index + 1]):
            continue
        if index >= (3 if mark in '.?!;' else (18 if first else 38)):
            return index + 1
    if len(text) >= (84 if first else 140):
        boundary = text.rfind(' ', 40, 84 if first else 140)
        if boundary >= 0:
            return boundary + 1
    return 0


def speech_parts(text):
    if not han.search(text):
        return [(bool(latin.search(text)), text)]
    parts = []
    start = 0
    for match in english_phrase.finditer(text):
        if not latin.search(match[0]):
            continue
        if match.start() > start:
            parts.append((False, text[start:match.start()]))
        parts.append((True, match[0]))
        start = match.end()
    if start < len(text):
        parts.append((False, text[start:]))
    return parts


def mandarin(text):
    audio = tts.generate(text.replace('|', '，').replace('—', '，'), sid=0, speed=1.13)
    if audio.sample_rate != SAMPLE_RATE:
        raise ValueError('Mandarin voice sample rate differs from playback rate')
    return np.asarray(audio.samples, dtype='<f4')


def trim_for_join(samples):
    if not len(samples):
        return samples
    voiced = np.flatnonzero(np.abs(samples) > max(.001, .009 * float(np.max(np.abs(samples)))))
    if not len(voiced):
        return samples[:0]
    # Leave a little context for quiet consonants and ramp away any edge clicks.
    pcm = samples[max(int(voiced[0]) - 240, 0):int(voiced[-1]) + 321].copy()
    fade = min(80, len(pcm) // 2)
    if fade:
        ramp = np.linspace(0, 1, fade, dtype=np.float32)
        pcm[:fade] *= ramp
        pcm[-fade:] *= ramp[::-1]
    return pcm


def speak(text):
    # Keep the DeepSeek name in the Mandarin voice inside Mandarin replies.
    if han.search(text):
        text = re.sub(r'(?<![A-Za-z0-9])Deep[ -]?Seek(?![A-Za-z0-9])', '迪普西克', text, flags=re.I)
    parts = speech_parts(text.strip())
    clips = []
    pause = 0
    with tts_lock:
        for use_english, part in parts:
            part = part.strip()
            if not part:
                continue
            pause = max(pause, pause_samples.get(part[0], 0))
            if use_english:
                pcm = np.frombuffer(english.render(part), dtype='<f4')
            elif any(char.isalnum() for char in part):
                pcm = mandarin(part)
            else:
                continue
            if len(parts) > 1:
                pcm = trim_for_join(pcm)
            if not len(pcm):
                continue
            if clips:
                clips.append(np.zeros(pause or 160, dtype='<f4'))
            clips.append(pcm)
            pause = pause_samples.get(part[-1], 0)
    return np.concatenate(clips).astype('<f4', copy=False).tobytes() if clips else b''


class Track:
    def __init__(self):
        self.state = np.zeros((2, 1, 128), np.float32)
        self.ctx = np.zeros(64, np.float32)
        self.rem = np.empty(0, np.float32)
        self.ds = duplex.create_stream_state()
        self.reference = np.empty(0, np.float32)
        self.capture = np.empty(0, np.float32)
        self.reset_onset()

    def reset_onset(self):
        self.onset = False
        self.speech_ticks = 0
        self.interrupt_ticks = 0
        self.near_ticks = 0

    def remove_echo(self, microphone, playback):
        # Search up to 200 ms back for a strongly correlated speaker return.
        # Leave the input untouched when there is no reliable echo match.
        reference = np.concatenate((self.reference, playback))
        self.reference = reference[-3200:]
        reference_active = bool(np.max(np.abs(reference)) > .008)
        energy = float(microphone @ microphone)
        if not reference_active or energy < .0002:
            return microphone, reference_active
        power = np.concatenate(([0.], np.cumsum(reference ** 2, dtype=np.float64)))
        power = power[len(microphone):] - power[:-len(microphone)]
        cross = correlate(reference, microphone, mode='valid', method='fft')
        similarity = np.abs(cross) / np.sqrt(np.maximum(power * energy, 1e-9))
        delay = int(np.argmax(similarity))
        if similarity[delay] < .75 or power[delay] < .0002:
            return microphone, reference_active
        echo = reference[delay:delay + len(microphone)] * (cross[delay] / power[delay])
        return (microphone - echo).astype(np.float32), reference_active

    def tick(self, microphone, playback):
        self.capture, reference_active = self.remove_echo(microphone, playback)
        self.rem = np.concatenate((self.rem, self.capture))
        probability = 0.
        while len(self.rem) >= 512:
            block, self.rem = self.rem[:512], self.rem[512:]
            result, self.state = vad.run(None, {
                'input': np.concatenate((self.ctx, block))[None, :],
                'sr': np.array(SAMPLE_RATE, dtype=np.int64),
                'state': self.state,
            })
            self.ctx = block[-64:]
            probability = max(probability, float(result.item()))

        scores = duplex.step_stream(self.ds, microphone, playback, use_duplex=True)
        no_speech, backchannel, interruption = map(float, scores['bargein'])
        voiced = probability > .51
        confirmed = voiced and interruption >= .65 and interruption > backchannel
        capture_power = float(np.mean(self.capture ** 2))
        independent = voiced and no_speech <= .20 and capture_power > .00005
        # Short commands can be labeled backchannel until they end. Permit a
        # sustained near-end signal that is loud even after echo subtraction.
        reference_power = float(np.mean(self.reference ** 2))
        near = voiced and capture_power > max(.035 ** 2, .55 ** 2 * reference_power)
        self.interrupt_ticks = self.interrupt_ticks + 1 if confirmed else 0
        self.near_ticks = self.near_ticks + 1 if near else 0
        self.speech_ticks = self.speech_ticks + 1 if (independent if reference_active else voiced) else 0
        if reference_active:
            self.onset = self.interrupt_ticks >= 2 or self.speech_ticks >= 5 or self.near_ticks >= 3
        else:
            self.onset = self.speech_ticks >= 2
        return probability, float(scores['eou'][0]), scores['bargein'].tolist()
