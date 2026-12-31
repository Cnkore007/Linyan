import ctypes as c
from pathlib import Path
import re
import threading

import espeakng_loader as loader
import numpy as np
import onnxruntime as ort
from scipy.signal import resample_poly

root = Path(__file__).resolve().parent / 'models' / 'english'
tokens = {symbol: int(index) for symbol, index in (
    line.rsplit(' ', 1) for line in (root / 'tokens.txt').read_text().splitlines()
)}
lib = c.CDLL(loader.get_library_path())
if lib.espeak_Initialize(2, 0, str(Path(loader.get_data_path()).resolve().parent).encode(), 0) <= 0:
    raise RuntimeError('English phonemizer unavailable')
if lib.espeak_SetVoiceByName(b'en-us'):
    raise RuntimeError('English voice unavailable')
lib.espeak_TextToPhonemes.argtypes = [c.POINTER(c.c_char_p), c.c_int, c.c_int]
lib.espeak_TextToPhonemes.restype = c.c_char_p
phonemizer_lock = threading.Lock()

opts = ort.SessionOptions()
opts.intra_op_num_threads = 2
opts.inter_op_num_threads = 1
voice = ort.InferenceSession(str(root / 'en_US-lessac-medium.onnx'), opts,
                             providers=['CPUExecutionProvider'])

# These spellings tell eSpeak how to say product names and initialisms.
pronunciations = {
    'chatgpt': 'Chat G P T', 'deepseek': 'Deep Seek', 'github': 'Git Hub',
    'macos': 'Mac O S', 'openai': 'Open A I', 'stepfun': 'Step Fun',
}
initialisms = frozenset('AI API ASR CPU GPU GPT HTML HTTP HTTPS ID JSON LLM OCR PDF SSH SQL TTS UI URL USB VPN'.split())
word = re.compile(r'[A-Za-z]+')
clause_end = re.compile(r'([,，|。?!！；;？:\n]+|\.(?=\s|$))')


def normalize(text):
    def replace(match):
        value = match[0]
        if value in initialisms:
            return ' '.join(value)
        return pronunciations.get(value.lower(), value)

    return word.sub(replace, text.replace('’', "'").replace('—', ', '))


def phoneme_ids(text):
    parts = clause_end.split(normalize(text))
    phonemes = []
    with phonemizer_lock:
        for index in range(0, len(parts), 2):
            chunk = parts[index].strip()
            if not chunk:
                continue
            item = c.c_char_p(chunk.encode())
            spoken = []
            while item.value:
                previous = item.value
                result = lib.espeak_TextToPhonemes(c.byref(item), 1, 2)
                if result:
                    spoken.extend(result.decode())
                if item.value == previous:
                    break
            if spoken:
                punctuation = parts[index + 1] if index + 1 < len(parts) else '.'
                mark = next((value for value in '.?!' if value in punctuation), ',')
                phonemes.extend((*spoken, mark))
    if not phonemes:
        return []
    padding = tokens['_']
    ids = [tokens['^'], padding]
    for symbol in phonemes:
        if symbol in tokens:
            ids.extend((tokens[symbol], padding))
    ids.append(tokens['$'])
    return ids


def render(text):
    ids = phoneme_ids(text)
    if not ids:
        return b''
    samples = voice.run(None, {
        'input': np.array([ids], np.int64),
        'input_lengths': np.array([len(ids)], np.int64),
        'scales': np.array([.52, 1.02, .65], np.float32),
    })[0].reshape(-1)
    return resample_poly(samples, 320, 441).astype('<f4').tobytes()
