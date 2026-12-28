import os,concurrent.futures,asyncio as a
import numpy as np
os.environ['HF_HUB_OFFLINE']='1'
pool=concurrent.futures.ThreadPoolExecutor(max_workers=1)
model=None
def decode(samples):
    global model
    if model is None:
        from mlx_audio.stt.utils import load_model
        model=load_model('models/qasr')
    return model.generate(samples,max_tokens=max(40,min(260,round(len(samples)/1300)+24)),temperature=0).text.strip()
async def prepare():
    from speech import speak
    # Warm up recognition with the built-in voice, without a bundled recording.
    samples=np.frombuffer(speak("Hello"),dtype="<f4")
    await a.get_running_loop().run_in_executor(pool,decode,samples)
async def recognize(samples):
    return await a.get_running_loop().run_in_executor(pool,decode,samples)
