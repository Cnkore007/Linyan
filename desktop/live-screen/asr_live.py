import asyncio
from concurrent.futures import ThreadPoolExecutor
import os
from pathlib import Path

import numpy as np

os.environ['HF_HUB_OFFLINE'] = '1'
model_path = Path(__file__).resolve().parent / 'models' / 'qasr'
pool = ThreadPoolExecutor(max_workers=1)
model = None

# A short local vocabulary biases spelling of familiar names. Leave language
# selection automatic so one turn can contain both Mandarin and English.
hotwords = [
    'Calendar', 'ChatGPT', 'Chrome', 'Claude', 'DeepSeek', 'Finder', 'GitHub',
    'Gmail', 'iPhone', 'Linyan', 'macOS', 'Magpie', 'OpenAI', 'pull request', 'Safari',
    'Slack', 'StepFun', 'Terminal', 'TextEdit', 'TypeScript', 'Visual Studio Code',
    '谷歌', '地址栏', '输入栏', '搜索框',
    '灵衍', '工作台', '粒子团', '草稿', '收起工作台', '结束语音', '关闭云端对话', '本地模式',
]


def decode(samples):
    global model
    if not len(samples) or not np.any(np.abs(samples) > .0001):
        return ''
    if model is None:
        from mlx_audio.stt.utils import load_model
        model = load_model(str(model_path))
    return model.generate(
        samples,
        max_tokens=max(40, min(260, round(len(samples) / 1300) + 24)),
        temperature=0,
        hotwords=hotwords,
    ).text.strip()


async def prepare():
    from speech import speak

    # Warm up the actual code-switching path without opening a microphone.
    samples = np.frombuffer(speak('你好，Hello。'), dtype='<f4')
    await recognize(samples)


async def recognize(samples):
    return await asyncio.get_running_loop().run_in_executor(pool, decode, samples)
