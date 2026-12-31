import asyncio,time,aiohttp,json
URL='http://127.0.0.1:3425/v1/chat/completions'
MODEL='stepfun-cn/deepseek-v4.1-flash'
system="你是灵衍，正在跟用户打电话。跟随用户当前使用的语言。中文用简体口语，中英混说时保留英文名称。把重点放在第一小句，通常用一两句话，不要格式符号、客套套话或复述问题。听清改口和否定。你在语音测试环境，只能聊天，不能操作文件、发送信息或执行任务。没有证据就简短追问。"
async def stream(session,history):
 data={'model':MODEL,'messages':[{'role':'system','content':system}]+history,'stream':True,'max_tokens':200,'thinking':{'type':'disabled'}}
 async with session.post(URL,json=data,allow_redirects=False) as res:
    if res.status!=200:
       print('http',res.status,flush=True)
       raise RuntimeError('接口返回 '+str(res.status))
    async for line in res.content:
        if not line.startswith(b'data:'):continue
        raw=line[5:].strip()
        if raw==b'[DONE]':return
        if not raw:continue
        part=json.loads(raw)
        if 'error' in part:raise RuntimeError('stream error')
        if not part.get('choices'):continue
        ch=part['choices'][0]
        if ch.get('finish_reason')=='length':raise RuntimeError('length')
        text=(ch.get('delta') or {}).get('content')
        if text:yield text,part.get('model','')
