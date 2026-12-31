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
from speech import Track,clause_cut,speak,np
intro='你好，我是灵衍。我在听。你可以说，打开记忆，或者收起工作台。'
# Keep the desktop tools available in the source while screen control is paused.
SCREEN_OPERATIONS_ENABLED=False
APP_ACTIONS={
    '打开工作台':'expand', '展开工作台':'expand',
    '收起工作台':'collapse', '回到粒子团':'collapse', '回到粒团':'collapse',
    '打开记忆':'memory', '查看记忆':'memory',
    '打开技能':'skills', '查看技能':'skills', '打开功法':'skills',
    '打开设置':'system', '打开灵衍设置':'system', '打开设定':'system',
    '返回对话':'home', '打开对话':'home', '回到对话':'home',
    '把上一句话作为草稿':'draft', '将上一句话作为草稿':'draft',
    '把上一句话做草稿':'draft', '把上一句存为草稿':'draft',
}
LOCAL_MODE_COMMANDS={
    '切换到本地模式', '切换本地模式', '本地模式', '只用本地',
    '停止云端对话', '关闭云端对话', '别上传', '不要上传', '不上传', '别联网', '不要联网', '不联网',
}
NATIVE_SCREEN_REQUEST=re.compile(
    r'^(?:请|帮我|给我|你能不能|你能|能不能|可以|先)*'
    r'(?:看看?(?:一下)?(?:我的|当前|电脑)?(?:屏幕|窗口)|看一下我(?:的)?屏幕|截图|截个图|'
    r'(?:打开|启动|切换到)(?:一下)?(?:谷歌浏览器|浏览器|计算器|访达|Chrome|Safari|Finder)|'
    r'(?:在|往)(?:Chrome|Safari|浏览器|地址栏|搜索框|输入栏).*?(?:搜索|输入|点击)|'
    r'(?:用|上)(?:Chrome|Safari|浏览器|谷歌|百度).*?搜|搜一下|搜索(?:一下|谷歌|百度)|'
    r'open(?:chrome|safari|finder)|(?:show|lookat)my(?:screen|window))',re.I)
SENSITIVE_TEXT=re.compile(r'密码|验证码|密钥|银行卡|令牌|token',re.I)
runtime.pop('left',None)
runtime.setdefault('calls',0)
active=False
import aiohttp,magpie,commands,asr_live,lens,desktop_loop,grounding
from screen_observer import ScreenObserver
def metric(kind,gen,**kw):
    print(json.dumps(dict(time=time.strftime('%T'),event=kind,turn=gen,**kw)),flush=True)
def elapsed(t):return round((time.monotonic()-t)*1000)
def filler(text):return bool(re.fullmatch(r'(?:[嗯呃唔啊额]+|h+m+|uh+|um+)[，。！、,.!?？… ]*',text.strip(),re.I))
class Talk:
 def __init__(self,ws,opts,client_native=False):
    self.client_native=client_native
    screen_allowed=SCREEN_OPERATIONS_ENABLED and not client_native
    control=screen_allowed and opts.get('control') is True
    cloud=opts.get('cloud') is True
    self.visual=screen_allowed and cloud and opts.get('visual') is True
    self.pointer=self.visual and opts.get('pointer') is True
    self.plan=self.bound=None
    self.draft=self.catalog=None
    self.general=screen_allowed and cloud and opts.get('general') is True
    self.observer=ScreenObserver(self.screen_status)
    self.observe_on_start=screen_allowed and opts.get('observe') is True
    self.extra=control and opts.get('extra') is True
    self.native_read=control and opts.get('native') is True
    self.ocr=self.native_read and opts.get('ocr') is True
    self.web_enabled=screen_allowed and opts.get('web') is True
    self.share_text=self.web_enabled and cloud and opts.get('share') is True
    self.text_only=not client_native and opts.get('textOnly') is True
    self.allowed={commands.chrome}
    self.view=commands.View()
    self.control=control;self.chatgen=-1
    self.ws=ws;self.cloud=cloud;self.track=Track();self.history=[];self.gen=0;self.job=None;self.pending={}
    self.ring=collections.deque(maxlen=8);self.frames=[];self.silent=0;self.heard=0
 async def screen_status(self,status):
    if not self.ws.closed:await self.send('screen_observer',**status)
 async def stop_screen(self):
    self.bound=self.plan=None
    self.general=self.visual=self.pointer=self.control=self.native_read=self.ocr=False
    await self.observer.close()
    if not self.ws.closed:await self.send('screen_off')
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
    if self.client_native and kind in ('picture','scene'):
        kw.pop('image',None)
        kw.pop('point',None)
    await self.ws.send_json(dict(kind=kind,gen=self.gen,**kw))
 async def voice(self,text,gen,**metrics):
    cleaned=re.sub(r'(?m)^\s{0,3}#{1,6}\s+','',text)
    cleaned=re.sub('[“”‘’*`<>「」]','',cleaned).strip()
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
                cut=clause_cut(buf,first=self.npart==0)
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
    if self.client_native and self.cloud:
        await commands.speak(self,0,'语音对话已开启。我在听。说关闭云端对话，可以切回本地指令。')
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
        if (self.client_native or self.general or not self.cloud) and filler(text):
            await self.send('listen')
            return
        clean=re.sub(r'[\s，。？！,.!?、]','',text)
        if clean.lower() in ('endconversation','endcall','stoplistening') or clean in ('结束对话','别听了','关闭麦克风','结束语音','退出对话','结束语音会话'):
            await self.send('end');return
        if clean.lower() in ('别说了','停','停下','停一下','等一下','先停一下','暂停','停止','停一停','不要说了','stop','stopscrolling','pause','wait','holdon','cancel'):
            await self.send('listen');return
        if self.client_native:
            command=clean.removeprefix('请').removeprefix('帮我')
            if command in LOCAL_MODE_COMMANDS:
                self.cloud=False
                self.history.clear()
                self.chatgen=-1
                await self.send('local')
                await commands.speak(self,gen,'已切换到本地指令。')
                return
            action=APP_ACTIONS.get(command)
            if action:
                await self.send('app_action',text=action)
                return
            if NATIVE_SCREEN_REQUEST.match(clean):
                await commands.speak(self,gen,'屏幕和其他应用的操作已暂停。')
                return
            if self.cloud and SENSITIVE_TEXT.search(clean):
                raise commands.Stop('检测到可能的敏感信息，这句话没有发送。')
            await self.send('user',text=text)
            if self.cloud:
                await self.dialogue(text,gen,asrms)
            elif clean in ('你好','灵衍你好','灵衍','在吗','你在吗','能听到我吗'):
                await commands.speak(self,gen,'我在听。当前是本地指令模式。')
            else:
                await commands.speak(self,gen,'当前可以用语音控制灵衍。要问问题，请开启 Magpie 语音对话。')
            return
        await self.send('user',text=text)
        if clean in ('停止控制','停止控机','退出控制','结束控制','关闭控制','关闭控机','停止控屏','停止操作'):
            await self.send('end');return
        if lens.norm(text) in lens.STOP_SCREEN:
            await self.stop_screen()
            await commands.speak(self,gen,'已停止看屏和桌面操作。')
            return
        if any(v in clean for v in ('本机','本地模式','不要上传','别上传','别发','不要发','别传','不要传','不上传','不联网','断网','不要联网','别联网')):
            await self.stop_screen()
            self.cloud=self.web_enabled=self.share_text=False;self.history.clear();await self.view.close()
            await self.send('local');await self.send('listen');return
        if self.cloud and clean.casefold() in ('deepseek','迪普西克','迪普赛克','深度求索'):
            await commands.speak(self,gen,'你想了解这个模型，还是在浏览器里搜索它？')
            return
        cmd=commands.parse(text) if SCREEN_OPERATIONS_ENABLED else None
        web_command=(self.web_enabled and cmd and (cmd[0]=='search' or
            (self.view.page and cmd[0] in ('nth','back','read','targets'))))
        if self.general and not web_command:
            if clean in ('退出操控','停止操作电脑'):
                await self.stop_screen();return
            desktop_request=(cmd or pending or re.search(
                r'屏幕|画面|界面|窗口|控件|放大|缩小|滚动|翻页|输入|地址栏|搜索框|填入|点击|按下|打开|切换|标签|页脚|算一下|再乘|再除|再加|再减|'
                r'\b(screen|display|window|click|tap|press|open|type|scroll|select|switch|calculate)\b',text,re.I))
            if desktop_request:
                await desktop_loop.handle(self,text,gen,pending,metric)
                return
        if lens.routing(self,text,cmd):
            metric('visual',gen)
            await lens.handle(self,text,cmd,pending,gen)
            return
        if cmd:
            metric('action',gen,op=cmd[0])
            text=await commands.handle(self,cmd,gen,asrms)
            if not text or gen!=self.gen:return
        if SENSITIVE_TEXT.search(clean):raise commands.Stop('这句话不会交给云端。')
        if not self.cloud:
            await self.voice('我听到的是，'+text[:90],gen,asr=asrms);await self.send('done');return
        if cmd:
            await self.cloud_request()
            await self.answer(gen,asrms,[dict(role='user',content=text)])
        else:
            await self.dialogue(text,gen,asrms)
    except commands.Stop as exc:
        if isinstance(exc, desktop_loop.ScreenStop):
            metric('desktop_window_stop',gen,reason=exc.code)
        if gen==self.gen and not self.ws.closed:
            await self.send('notice',text=str(exc))
            if not self.text_only and str(exc)!='没有执行操作。':
                await commands.speak(self,gen,str(exc))
    except a.CancelledError:
        raise
    except Exception as exc:
        metric("error",gen,name=type(exc).__name__)
        if gen==self.gen and not self.ws.closed:
            message='本轮未收到可播放的回复，可以继续说话'
            if self.client_native and self.chatgen==gen and not self.npart:
                self.chatgen=-1
                try:
                    await self.voice('这次没有收到 Magpie 的回复。请检查 Magpie 和模型连接。',gen)
                    if gen==self.gen:await self.send('done')
                except Exception:
                    pass
            if gen==self.gen:await self.send('notice',text=message)
 async def dialogue(self,text,gen,asrms):
    self.chatgen=gen
    self.history=self.history[-15:]+[dict(role='user',content=text)]
    await self.cloud_request()
    await self.answer(gen,asrms,self.history[:])
 async def frame(self,data):
    x,y=np.frombuffer(data,dtype='<f4').reshape(2,640)
    if not np.isfinite(x).all() or not np.isfinite(y).all():return
    v,e,_=await a.to_thread(self.track.tick,x,y)
    capture=self.track.capture
    self.ring.append(capture)
    if not self.frames:
        if not self.track.onset:return
        self.cancel()
        self.frames=list(self.ring);self.heard=2;self.silent=0
        await self.send('onset')
    else:
        self.frames.append(capture)
    if v>.34:
        self.silent=0;self.heard+=1
    else:self.silent+=1
    # Decode locally during the endpoint wait. Never act on a provisional utterance.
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
    pcm=np.concatenate(self.frames);self.frames=[];self.ring.clear();self.track.reset_onset()
    self.pause_ms=self.silent*40;self.decode_start=time.monotonic()
    await self.send('decode',ms=self.pause_ms)
    draft,self.draft=self.draft,None
    self.job=a.create_task(self.respond(pcm,self.gen,draft=draft))
 async def run(self):
    self.npart=0
    self.client=aiohttp.ClientSession(timeout=aiohttp.ClientTimeout(total=18,connect=3))
    await self.send('ready',cloud=self.cloud,calls=runtime['calls'])
    watcher=a.create_task(commands.watch(self)) if SCREEN_OPERATIONS_ENABLED and not self.client_native else None
    try:
        if self.observe_on_start:self.observer.start()
        if not self.text_only:self.job=a.create_task(self.intro())
        async for m in self.ws:
            if m.type==WSMsgType.BINARY and len(m.data)==5120:
                await self.frame(m.data)
            elif m.type==WSMsgType.TEXT:
                if m.data=='stop':break
                if m.data=='screen-off':
                    self.cancel()
                    self.frames=[];self.ring.clear();self.track.reset_onset()
                    await self.stop_screen()
                if m.data=='cut' or re.fullmatch(r'cut:[0-9]{1,12}',m.data):
                    self.plan=None;self.cancel();self.frames=[];self.ring.clear();self.track.reset_onset()
                    if m.data=='cut':await self.send('listen')
                    else:await self.send('cut',id=int(m.data[4:]))
                if m.data.startswith('say:') and 4<len(m.data)<170 and self.text_only:
                    self.cancel();self.frames=[];self.track.reset_onset();self.ring.clear()
                    self.pause_ms=0;self.decode_start=time.monotonic()
                    await self.send('onset')
                    if self.general:self.catalog=a.create_task(grounding.prepare())
                    self.job=a.create_task(self.respond(None,self.gen,m.data[4:]))
                if re.fullmatch(rf'played:{self.gen}:[0-9]{{1,8}}',m.data):
                    i=int(m.data.split(':')[2]);piece=self.pending.pop(i,None)
                    if self.gen>0 and self.cloud and piece and self.chatgen==self.gen:
                        if self.history and self.history[-1]['role']=='assistant':
                            self.history[-1]['content']+=piece
                        else:self.history.append(dict(role='assistant',content=piece))
                if re.fullmatch(rf'play:{self.gen}:[0-9]{{1,8}}',m.data):
                    metric('play_scheduled',self.gen,after_vad_ms=int(m.data.split(':')[2]))
    finally:
        self.cancel()
        if watcher:watcher.cancel()
        await self.observer.close()
        await a.gather(*[task for task in (self.job,watcher) if task],return_exceptions=True)
        await self.client.close()
        await self.view.close()
async def ws(req):
    global active
    client_native=req.path=='/native-live'
    expected_origin='linyan://desktop' if client_native else origin
    if req.host!=host or req.headers.get('Origin')!=expected_origin:raise web.HTTPForbidden()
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
            await Talk(w,hello,client_native).run()
        finally:
            active=False
            metric('disconnected',0,code=w.close_code)
    except (a.TimeoutError,ConnectionError,ValueError):
        await w.close(code=4002,message=b'connection')
    except Exception as exc:
        metric('session_error',0,name=type(exc).__name__)
        await w.close(code=1011,message=b'server')
    return w
async def health(req):
    if req.host!=host:raise web.HTTPForbidden()
    return web.json_response(dict(instance=support.fingerprint(key),busy=active,calls=runtime['calls'],
        native_audio=True,native_app_control=True,native_dialogue=True,**capabilities),headers={'Cache-Control':'no-store'})
async def page(req):
    if req.host!=host:raise web.HTTPForbidden()
    port=req.query.get('workbench_port','')
    bridge=''
    if re.fullmatch(r'[1-9][0-9]{0,4}',port) and int(port)<=65535:
        bridge=' http://127.0.0.1:'+port
    policy=("default-src 'self'; img-src 'self' data:; style-src 'unsafe-inline'; "
        f"script-src 'self' 'unsafe-inline'; connect-src 'self' ws://{host}{bridge}; frame-ancestors 'none'; base-uri 'none'")
    return web.Response(text=Path('index.html').read_text(),content_type='text/html',headers={
        'Cache-Control':'no-store','Referrer-Policy':'no-referrer','X-Frame-Options':'DENY','Content-Security-Policy':policy})
async def capture_worklet(req):
    if req.host!=host:raise web.HTTPForbidden()
    return web.FileResponse(Path('capture-worklet.js'),headers={'Cache-Control':'no-store'})
async def main():
    global capabilities
    await asr_live.prepare()
    capabilities=(json.loads(await commands.local('screen','permissions'))
                  if SCREEN_OPERATIONS_ENABLED else dict(capture=False,pointer=False))
    metric('started',0,**capabilities)
    app=web.Application()
    app.router.add_get('/health',health)
    app.router.add_get('/capture-worklet.js',capture_worklet)
    app.router.add_get('/',page);app.router.add_get('/live',ws)
    app.router.add_get('/native-live',ws)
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
