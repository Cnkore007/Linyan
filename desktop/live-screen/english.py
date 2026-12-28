from pathlib import Path
import ctypes as c, re
import espeakng_loader as loader,numpy as np,onnxruntime as ort
from scipy.signal import resample_poly
root=Path(__file__).resolve().parent/'models/english'
tokens={s.rsplit(' ',1)[0]:int(s.rsplit(' ',1)[1]) for s in (root/'tokens.txt').read_text().splitlines()}
lib=c.CDLL(loader.get_library_path())
if lib.espeak_Initialize(2,0,str(Path(loader.get_data_path()).parent).encode(),0)<=0 or lib.espeak_SetVoiceByName(b'en-us'):
    raise RuntimeError('English voice unavailable')
lib.espeak_TextToPhonemes.restype=c.c_char_p
opts=ort.SessionOptions();opts.intra_op_num_threads=2;opts.inter_op_num_threads=1
voice=ort.InferenceSession(str(root/'en_US-lessac-medium.onnx'),opts,providers=['CPUExecutionProvider'])
def render(text):
    chars=[]
    for chunk in re.split('[,，|。?!！；;？]',text):
        if not chunk.strip():continue
        item=c.c_char_p(chunk.strip().encode())
        for _ in range(25):
            if not item.value:break
            ph=lib.espeak_TextToPhonemes(c.byref(item),1,2)
            if not ph:break
            chars.extend(ph.decode())
        chars.append(',')
    if not chars:return b''
    chars[-1]='.'
    ids=[1]
    for ch in chars:
        if ch in tokens:ids.extend((tokens[ch],0))
    ids.append(2)
    out=voice.run(None,{'input':np.array([ids],np.int64),'input_lengths':np.array([len(ids)],np.int64),'scales':np.array([.52,1.02,.65],np.float32)})[0].reshape(-1)
    return resample_poly(out,320,441).astype('<f4').tobytes()
