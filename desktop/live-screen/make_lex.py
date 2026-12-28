from pathlib import Path
import espeakng_loader as loader, ctypes as c, cmudict, re
lib=c.CDLL(loader.get_library_path())
path=Path(loader.get_data_path())
assert lib.espeak_Initialize(2,0,str(path.parent).encode(),0)>0
assert not lib.espeak_SetVoiceByName(b'en-us')
lib.espeak_TextToPhonemes.restype=c.c_char_p
folder=Path('models/matcha-icefall-zh-en')
allowed={s.split(' ')[0] for s in (folder/'tokens.txt').read_text().splitlines()}
def phonemes(text):
    item=c.c_char_p(text.encode())
    out=lib.espeak_TextToPhonemes(c.byref(item),1,2).decode().replace('tʃ','ʧ').replace('dʒ','ʤ')
    return ' '.join(x for x in out if x in allowed)
words={s for s in cmudict.words() if re.fullmatch('[a-z]+',s)}
words.update('deepseek deep seek openai chatgpt gemini github python api chrome safari iphone macos google youtube tiktok wechat app store siri kimi alibaba qwen magpie'.split())
words.update('abcdefghijklmnopqrstuvwxyz')
override={'deepseek':'deep seek','openai':'open A I','chatgpt':'chat G P T','github':'git hub','api':'A P I','macos':'mac O S','wechat':'we chat','tiktok':'tick tock'}
with (folder/'bilingual.txt').open('w') as f:
    print((folder/'lexicon.txt').read_text().rstrip(),file=f)
    for w in sorted(words):
        ph=phonemes(override.get(w,w))
        if ph:print(w,ph,file=f)
print(len(words))
