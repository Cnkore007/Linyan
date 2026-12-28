from pathlib import Path
import re, numpy as np, onnxruntime as ort, sherpa_onnx as sh, threading
from duplexturn.nano import DuplexTurnNanoONNX
base=Path(__file__).resolve().parent/'models'
t=base/"matcha-icefall-zh-en"
ttm=sh.OfflineTtsMatchaModelConfig(acoustic_model=str(t/'model-steps-3.onnx'),vocoder=str(base/'vocos-16khz-univ.onnx'),tokens=str(t/'tokens.txt'),lexicon=str(t/'bilingual.txt'),data_dir=str(t/'espeak-ng-data'))
tts=sh.OfflineTts(sh.OfflineTtsConfig(model=sh.OfflineTtsModelConfig(matcha=ttm,num_threads=2),rule_fsts=','.join(str(t/(i+'-zh.fst')) for i in ['date','number','phone'])))
opts=ort.SessionOptions();opts.intra_op_num_threads=1; opts.inter_op_num_threads=1
vad=ort.InferenceSession(str(base/'silero_vad_v5.onnx'),opts,providers=['CPUExecutionProvider'])
duplex=DuplexTurnNanoONNX(*['duplexturn_nano_v21_'+i+'_int8.onnx' for i in ['eou','duplex']],num_threads=1)
tl=threading.Lock()
words={line.split()[0] for line in (t/'bilingual.txt').read_text().splitlines() if line and line[0].isascii() and line.split()}
def pronounce(s):
 def word(m):
    w=m[0]
    if w.lower() in words and w not in ('AI','UI','URL','ASR','TTS','LLM','GPT','PDF','USB'):return w.lower()
    return ' '.join(w.lower())
 return re.sub('[A-Za-z]+',word,s.replace('|','，').replace('—','，'))
import english
def speak(s):
 s=re.sub('deepseek','Deep Seek',s,flags=re.I)
 with tl:
    if re.search('[a-zA-Z]',s) and not re.search('[一-龥]',s):
        audio=english.render(s)
        if audio:return audio
    s=pronounce(s)
    audio=tts.generate(s, sid=0, speed=1.13)
    assert audio.sample_rate==16000
    return np.asarray(audio.samples,dtype='<f4').tobytes()
class Track:
 def __init__(self):
    self.state=np.zeros((2,1,128),np.float32);self.ctx=np.zeros(64,np.float32);self.rem=np.empty(0,np.float32)
    self.ds=duplex.create_stream_state()
 def tick(self,x,y):
    self.rem=np.concatenate((self.rem,x)); v=0.
    while len(self.rem)>=512:
        a=self.rem[:512];self.rem=self.rem[512:]
        p,self.state=vad.run(None,{'input':np.concatenate((self.ctx,a))[None,:],'sr':np.array(16000,dtype='int64'),'state':self.state})
        self.ctx=a[-64:];v=max(v,float(p.item()))
    out=duplex.step_stream(self.ds,x,y,use_duplex=True)
    return v,float(out['eou'][0]),out['bargein'].tolist()
