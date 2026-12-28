import asyncio as a, json, secrets, socket, os, re, time, contextlib, collections, logging, tempfile
from aiohttp import web, WSMsgType
import sys,support
os.umask(0o077)
runner_lock=support.lock("voice.lock")
from pathlib import Path
logging.getLogger('aiohttp.access').disabled=True
sock=socket.socket()
sock.setsockopt(socket.SOL_SOCKET,socket.SO_REUSEADDR,1)
if sys.argv[1:2]==['--resume']:
    runtime=support.state()
    if runtime['id']!=sys.argv[2] or runtime.get('ended') or runtime['until']<=time.time():sys.exit(0)
    origin,key=runtime['url'].split('/#')
    sock.bind(('127.0.0.1',int(origin.rsplit(':',1)[1])))
else:
    key=secrets.token_urlsafe(24)
    sock.bind(('127.0.0.1',0))
    runtime=dict(id=secrets.token_hex(8),until=time.time()+3600,calls=0)
host='127.0.0.1:'+str(sock.getsockname()[1])
origin='http://'+host
launch=origin+'/#'+key
runtime['url']=launch
from speech import Track,speak,np
intro='你好，我是灵衍。现在我们可以边听边说。你可以试着在我说话的时候插一句，比如，等一下，我想换个话题。'
runtime.pop('left',None)
runtime.setdefault('calls',0)
active=False
import aiohttp,magpie,commands,asr_live,lens,desktop_loop,grounding
def metric(kind,gen,**kw):
    print(json.dumps(dict(time=time.strftime('%T'),event=kind,turn=gen,**kw)),flush=True)
def elapsed(t):return round((time.monotonic()-t)*1000)
def filler(text):return bool(re.fullmatch(r'(?:[嗯呃唔啊额]+|h+m+|uh+|um+)[，。！、,.!?？… ]*',text.strip(),re.I))
class Talk:
 def __init__(self,ws,opts):
    control=opts.get('control') is True
    cloud=opts.get('cloud') is True
    self.visual=cloud and opts.get('visual') is True
    self.pointer=self.visual and opts.get('pointer') is True
    self.plan=self.bound=None
    self.draft=self.catalog=None
    self.general=cloud and opts.get('general') is True
    self.extra=control and opts.get('extra') is True
    self.native_read=control and opts.get('native') is True
    self.ocr=self.native_read and opts.get('ocr') is True
    self.web_enabled=opts.get('web') is True
    self.share_text=self.web_enabled and cloud and opts.get('share') is True
    self.text_only=opts.get('textOnly') is True
    self.allowed={commands.chrome}
    self.view=commands.View()
    self.control=control;self.chatgen=-1
    self.ws=ws;self.cloud=cloud;self.track=Track();self.history=[];self.gen=0;self.job=None;self.pending={}
    self.ring=collections.deque(maxlen=8);self.frames=[];self.silent=0;self.hit=0;self.heard=0;self.last=time.monotonic()
 async def cloud_request(self):
    runtime['calls']+=1
    support.publish(support.STATE,json.dumps(runtime))
    await self.send('waiting',calls=runtime['calls'])
 def cancel(self):
    if self.pending or (self.job and not self.job.done() and not self.ws.closed):metric("interrupted",self.gen)
    self.gen+=1
    for task in (self.draft,self.catalog):
        if task:task.cancel()
    self.draft=self.catalog=None
    if self.job:self.job.cancel()
    self.pending={}
 async def send(self,kind,**kw):
    await self.ws.send_json(dict(kind=kind,gen=self.gen,**kw))
 async def voice(self,text,gen,**metrics):
    cleaned=re.sub('[“”‘’*#`<>「」]','',text).strip()
    if not cleaned:return
    if gen!=self.gen:return
    if self.text_only:
        self.npart+=1;await self.send('caption',text=text);return
    ts=time.monotonic()
    b=await a.to_thread(speak,cleaned)
    if gen!=self.gen:return
    if not b:raise ValueError()
    part=self.npart; self.npart+=1
    self.pending[part]=text
    if part==0 and gen>0:
        metrics.update(tts=elapsed(ts),pcm_ready_after_decode=elapsed(self.decode_start),silence=self.pause_ms)
        metric('first_pcm',gen,**metrics)
    await self.send('voice',text=text,part=part,metrics=metrics)
    await self.ws.send_bytes(b)
 async def answer(self,gen,asrms,context):
    t=time.monotonic();buf='';first=None
    async with contextlib.aclosing(magpie.stream(self.client,context)) as stream:
        async for delta,model in stream:
            if gen!=self.gen:return
            if model and model not in (magpie.MODEL,'deepseek-v4.1-flash'):raise RuntimeError('provider mismatch')
            if first is None:first=elapsed(t)
            buf+=delta
            while True:
                cut=next((i+1 for i,c in enumerate(buf) if (c in '。！？；\n' and i>=2) or (c in '，：' and i>=(7 if self.npart==0 else 16))),0)
                if not cut:break
                piece,buf=buf[:cut].strip(),buf[cut:]
                if piece:await self.voice(piece,gen,asr=asrms,cloud_first=first,cloud_clause=elapsed(t))
    if buf.strip():await self.voice(buf.strip(),gen,asr=asrms,cloud_first=first,cloud_clause=elapsed(t))
    if not self.npart:raise ValueError()
    await self.send('done')
 async def intro(self):
    if self.general:
        await self.voice('说出你要做的事，我会看着窗口操作。',0)
        if self.gen==0:await self.send('done')
        return
    if self.visual:
        await self.voice('请先把目标窗口切到前台，再说，看屏幕。',0)
        if self.gen==0:await self.send('done')
        return
    await self.voice('我在听。可以说，搜索，加上关键词。' if self.web_enabled else ('我在听，可以说，打开计算器。' if self.control else intro),0)
    if self.gen==0:await self.send('done')
 async def respond(self,samples,gen,typed=None,draft=None):
    try:
        pending,self.plan=self.plan,None
        self.npart=0
        if draft:
            try:text=await draft
            except Exception:text=await asr_live.recognize(samples)
            if not text:text=await asr_live.recognize(samples)
        else:text=typed if typed else await asr_live.recognize(samples)
        if self.general or not self.cloud:metric("recognition",gen,early=draft is not None,typed=bool(typed),decode_ms=elapsed(self.decode_start),pause_ms=self.pause_ms)
        asrms=elapsed(self.decode_start)
        if gen!=self.gen:return
        if not text:
            await self.send('notice',text='没听清，请再说一次');return
        if (self.general or not self.cloud) and filler(text):
            await self.send('listen')
            return
        await self.send('user',text=text)
        clean=re.sub(r'[\s，。？！,.!?、]','',text)
        if clean.lower() in ('endconversation','endcall','stoplistening') or clean in ('停止控制','停止控机','退出控制','结束控制','关闭控制','关闭控机','停止控屏','停止操作'):
            await self.send('end');return
        if clean in ('结束对话','别听了','关闭麦克风','结束语音','退出对话'):
            await self.send('end');return
        if clean in ('别说了','停','停下','停一下','等一下','先停一下','暂停','停止','停一停','不要说了'):
            await self.send('listen');return
        if any(v in clean for v in ('本机','本地模式','不要上传','别上传','别发','不要发','别传','不要传','不上传','不联网','断网','不要联网','别联网')):
            self.bound=None;self.general=self.visual=self.pointer=self.cloud=self.web_enabled=self.share_text=False;self.history.clear();await self.view.close()
            await self.send('local');await self.send('listen');return
        if self.general:
            if clean in ('退出操控','停止操作电脑','停止看屏','结束看屏'):
                self.general=False;self.bound=None;await self.send('end');return
            await desktop_loop.handle(self,text,gen,pending,metric)
            return
        cmd=commands.parse(text)
        if lens.routing(self,text,cmd):
            metric('visual',gen)
            await lens.handle(self,text,cmd,pending,gen)
            return
        if cmd:
            metric('action',gen,op=cmd[0])
            text=await commands.handle(self,cmd,gen,asrms)
            if not text or gen!=self.gen:return
        if re.search('密码|验证码|密钥|银行卡|令牌|token',clean,re.I):raise commands.Stop('这句话不会交给云端。')
        if not self.cloud:
            await self.voice('我听到的是，'+text[:90],gen,asr=asrms);await self.send('done');return
        if cmd:
            context=[dict(role='user',content=text)]
        else:
            self.chatgen=gen
            self.history.append(dict(role='user',content=text))
            context=self.history[-16:]
        await self.cloud_request()
        await self.answer(gen,asrms,context)
    except commands.Stop as exc:
        if gen==self.gen and not self.ws.closed:
            await self.send('notice',text=str(exc))
            if not self.text_only and str(exc)!='没有执行操作。':
                await commands.speak(self,gen,str(exc))
    except a.CancelledError:
        raise
    except Exception as exc:
        metric("error",gen,name=type(exc).__name__)
        if gen==self.gen and not self.ws.closed: await self.send('notice',text='本轮未收到可播放的回复，可以继续说话')
 async def frame(self,data):
    x,y=np.frombuffer(data,dtype='<f4').reshape(2,640)
    if not np.isfinite(x).all() or not np.isfinite(y).all():return
    v,e,b=await a.to_thread(self.track.tick,x,y)
    self.ring.append(x)
    self.hit=self.hit+1 if v>.51 else 0
    if not self.frames:
        if self.hit<2:return
        self.cancel()
        self.frames=list(self.ring);self.heard=2;self.silent=0
        await self.send('onset')
    else:
        self.frames.append(x)
    if v>.34:
        self.silent=0;self.heard+=1
    else:self.silent+=1
    # Decode locally during the endpoint wait. Never act on a provisional utterance.
    if self.general or not self.cloud:
        if v>.34 and self.draft:
            self.draft.cancel()
            self.draft=None
        if self.silent==4 and self.heard>=4 and not self.draft:
            self.draft=a.create_task(asr_live.recognize(np.concatenate(self.frames)))
            if self.general and not self.catalog:self.catalog=a.create_task(grounding.prepare())
    if self.silent<20 and not (self.silent>=8 and e>=.50) and len(self.frames)<650:return
    # Keep a hesitation with the phrase that follows it, without delaying normal turns.
    if self.silent<34 and self.draft and self.draft.done() and not self.draft.cancelled() and not self.draft.exception():
        if filler(self.draft.result()):return
    pcm=np.concatenate(self.frames);self.frames=[];self.ring.clear();self.hit=0
    self.pause_ms=self.silent*40;self.decode_start=time.monotonic()
    await self.send('decode',ms=self.pause_ms)
    draft,self.draft=self.draft,None
    self.job=a.create_task(self.respond(pcm,self.gen,draft=draft))
 async def run(self):
    self.npart=0
    self.client=aiohttp.ClientSession(timeout=aiohttp.ClientTimeout(total=18,connect=3))
    await self.send('ready',cloud=self.cloud,calls=runtime['calls'])
    watcher=a.create_task(commands.watch(self)) if self.control or self.web_enabled or self.visual or self.general else None
    if not self.text_only:self.job=a.create_task(self.intro())
    try:
        async for m in self.ws:
            if m.type==WSMsgType.BINARY and len(m.data)==5120:
                await self.frame(m.data)
            elif m.type==WSMsgType.TEXT:
                if m.data=='stop':break
                if m.data=='cut':
                    self.plan=None;self.cancel();self.frames=[];self.ring.clear();self.hit=0
                    await self.send('listen')
                if m.data.startswith('say:') and 4<len(m.data)<170 and self.text_only:
                    self.cancel();self.frames=[];self.hit=0;self.ring.clear()
                    self.pause_ms=0;self.decode_start=time.monotonic()
                    await self.send('onset')
                    if self.general:self.catalog=a.create_task(grounding.prepare())
                    self.job=a.create_task(self.respond(None,self.gen,m.data[4:]))
                if m.data.startswith('played:'+str(self.gen)+':'):
                    i=int(m.data.split(':')[2]);piece=self.pending.pop(i,None)
                    if self.gen>0 and self.cloud and piece and self.chatgen==self.gen:
                        if self.history and self.history[-1]['role']=='assistant':
                            self.history[-1]['content']+=piece
                        else:self.history.append(dict(role='assistant',content=piece))
                if m.data.startswith('play:'+str(self.gen)+':'):
                    metric('play_scheduled',self.gen,after_vad_ms=int(m.data.split(':')[2]))
    finally:
        self.cancel()
        if watcher:watcher.cancel()
        await a.gather(*[task for task in (self.job,watcher) if task],return_exceptions=True)
        await self.client.close()
        await self.view.close()
async def ws(req):
    global active
    if req.host!=host or req.headers.get('Origin')!=origin:raise web.HTTPForbidden()
    w=web.WebSocketResponse(max_msg_size=8192,heartbeat=12,compress=False);await w.prepare(req)
    try:
        hello=await w.receive_json(timeout=5)
        if not isinstance(hello,dict) or not isinstance(hello.get('token'),str) or not secrets.compare_digest(hello['token'].encode(),key.encode()):
            await w.close(code=4003,message=b'expired')
            return w
        if active:
            await w.send_json(dict(kind='busy'));return w
        if hello.get('calculator') is True:
            await w.close(code=4003,message=b'old-version');return w
        active=True
        metric('connected',0)
        try:
            await a.wait_for(Talk(w,hello).run(),timeout=600)
        finally:
            active=False
            metric('disconnected',0,code=w.close_code)
    except a.TimeoutError:
        await w.close(code=4008,message=b'timeout')
    except (ConnectionError,ValueError):
        await w.close(code=4002,message=b'connection')
    except Exception as exc:
        metric('session_error',0,name=type(exc).__name__)
        await w.close(code=1011,message=b'server')
    return w
async def health(req):
    if req.host!=host:raise web.HTTPForbidden()
    return web.json_response(dict(instance=support.fingerprint(key),busy=active,calls=runtime['calls'],
        **capabilities),headers={'Cache-Control':'no-store'})
async def page(req):
    if req.host!=host:raise web.HTTPForbidden()
    return web.Response(text=Path('index.html').read_text(),content_type='text/html',headers={'Cache-Control':'no-store','Referrer-Policy':'no-referrer','X-Frame-Options':'DENY','Content-Security-Policy':"default-src 'self'; img-src 'self' data:; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self' ws://"+host+"; frame-ancestors 'none'"})
async def main():
    global capabilities
    await asr_live.prepare()
    capabilities=json.loads(await commands.local('screen','permissions'))
    metric('started',0,**capabilities)
    app=web.Application()
    app.router.add_get('/health',health)
    app.router.add_get('/',page);app.router.add_get('/live',ws)
    runner=web.AppRunner(app,access_log=None);await runner.setup()
    await web.SockSite(runner,sock).start()
    os.umask(0o077)
    support.publish(support.STATE,json.dumps(runtime))
    support.publish(support.URL,launch)
    print('ready',flush=True)
    await a.sleep(max(0,runtime["until"]-time.time()))
    while active:await a.sleep(10)
    runtime['ended']=True
    support.publish(support.STATE,json.dumps(runtime))
    await runner.cleanup()
if __name__=='__main__':a.run(main())
