import asyncio as a, html, re,ipaddress,urllib.parse as url,xml.etree.ElementTree as ET, socket,base64
from playwright.async_api import async_playwright
from apps import norm
class Stop(Exception):pass
def public(s):
    try:
        p=url.urlsplit(s);host=p.hostname or ''
        if not p.scheme=='https' or p.username or p.password or p.port not in (443,None) or '.' not in host or host.endswith(('.local','.internal','.localhost')):return False
        if not re.fullmatch(r'[a-z0-9.-]+\.[a-z]{2,}',host):return False
        return True
    except ValueError:return False
async def lookup(c,q):
    async with c.get('https://cn.bing.com/search',params={'format':'rss','setlang':'zh-hans','q':q},allow_redirects=False,timeout=9) as r:
        if r.status!=200:raise Stop('必应搜索未返回结果。')
        data=await r.read()
        if len(data)>600000 or b'<!ENTITY' in data:raise Stop('搜索结果不可用。')
    rows=[]
    for item in ET.fromstring(data).findall('.//item'):
        href=item.findtext('link') or ''
        if not public(href) or any(i[0]==href for i in rows):continue
        title=(item.findtext('title') or '').strip()[:100]
        if title:rows.append((href,title, (item.findtext('description') or '')[:180]))
    if not rows:raise Stop('没有找到能显示的网页。')
    return rows[:8]
def sheet(q,rows):
    s='''<!doctype html><html lang="zh-CN"><meta charset="utf-8"><style>
    body{font:18px/1.55 -apple-system,sans-serif;color:#193d38;margin:30px 42px;background:#fff}
    h2{font-size:24px}span{font-size:15px;color:#497668}a{display:block;color:#16585d;font-size:22px;font-weight:600;text-decoration:none}article{padding:16px 0;border-top:1px solid #d5e6df}p{margin:4px 0;color:#4b5b55}b{color:#a06b2c;margin-right:14px}</style><title>网页搜索</title><span>灵衍　/　必应 · 网页搜索</span><h2>'''+html.escape(q)+'</h2>'
    for i,(u,title,desc) in enumerate(rows,1):
        s+='<article><a href="'+html.escape(u)+'"><b>'+str(i)+'</b>'+html.escape(title)+'</a><span>'+html.escape(url.urlsplit(u).hostname)+'</span><p>'+html.escape(desc)+'</p></article>'
    return s+'</html>'
SNAP="""() => {
 const visible=e=>{let r=e.getBoundingClientRect(),c=getComputedStyle(e);return r.bottom>0&&r.right>0&&r.top<innerHeight&&r.left<innerWidth&&r.height>1&&r.width>1&&c.display!='none'&&c.visibility==='visible'&&c.opacity!='0'&&e.contains(document.elementFromPoint(Math.min(innerWidth-1,Math.max(1,r.left+r.width/2)),Math.min(innerHeight-1,Math.max(1,r.top+r.height/2))))};
 let links=Array.from(document.querySelectorAll('a[href]')).filter(visible).map(e=>[e.href,(e.innerText||e.getAttribute('aria-label')||'').trim().slice(0,110)]).filter(a=>a[1]).slice(0,55);
 let parts=[],n=0,w=document.createTreeWalker(document.body,NodeFilter.SHOW_TEXT);
 while(w.nextNode()&&n++<4500&&parts.length<125){let e=w.currentNode.parentElement,v=w.currentNode.nodeValue.trim();if(!v||!e||getComputedStyle(e).opacity=='0'||getComputedStyle(e).visibility!='visible'||e.closest('script,style,textarea,input,select,[contenteditable]'))continue;let r=document.createRange();r.selectNodeContents(w.currentNode);for(const b of r.getClientRects()){if(b.width>0&&b.height>0&&b.top>=0&&b.bottom<=innerHeight&&b.right>0&&b.left<innerWidth&&e.contains(document.elementFromPoint(Math.max(1,Math.min(innerWidth-1,b.left+b.width/2)),b.top+b.height/2))){parts.push(v.slice(0,170));break}}}
 return {title:document.title.slice(0,70),text:parts.join(' ').slice(0,1450),links:links,y:scrollY,href:location.href};
}"""
class View:
 def __init__(self):
    self.pw=self.browser=self.page=None;self.results=[];self.query='';self.onresults=False;self.lock=a.Lock()
 async def safe(self,route):
    u=route.request.url
    if not public(u) or route.request.method not in ('GET','HEAD') or route.request.resource_type in ('media','websocket','eventsource'):return await route.abort()
    if re.search('logout|signout|delete|checkout|payment|unsubscribe|authorize|download|remove|purchase',u,re.I):return await route.abort()
    try:
        host=url.urlsplit(u).hostname
        addrs=await a.wait_for(a.get_running_loop().getaddrinfo(host,443,type=socket.SOCK_STREAM),2)
        if not addrs or any(not ipaddress.ip_address(row[4][0]).is_global and ipaddress.ip_address(row[4][0]) not in ipaddress.ip_network('198.18.0.0/16') for row in addrs):return await route.abort()
    except Exception:return await route.abort()
    await route.continue_()
 async def start(self):
    if self.page is not None:return
    self.pw=await async_playwright().start()
    self.browser=await self.pw.chromium.launch(channel='chrome',headless=True,args=['--disable-background-networking','--disable-notifications'])
    ctx=await self.browser.new_context(viewport={'width':1000,'height':740},locale='zh-CN',service_workers='block',accept_downloads=False,permissions=[])
    await ctx.route('**/*',self.safe)
    self.page=await ctx.new_page();self.page.set_default_timeout(8500)
    self.page.on('popup',lambda p:a.create_task(p.close()))
 async def close(self):
    if self.browser:await self.browser.close()
    if self.pw:await self.pw.stop()
    self.page=self.browser=self.pw=None
 async def show(self):
    if not self.results:raise Stop('还没有搜索记录。')
    await self.page.goto('about:blank')
    await self.page.set_content(sheet(self.query,self.results));self.onresults=True
 async def search(self,c,q):
    rows=await lookup(c,q)
    await self.start()
    self.query=q;self.results=rows;await self.show()
 async def snap(self):
    if not self.page:raise Stop('请先说，搜索，加上关键词。')
    return await self.page.evaluate(SNAP)
 async def picture(self):
    data=await self.page.screenshot(type='jpeg',quality=72,timeout=2000)
    return base64.b64encode(data).decode()
 async def move(self,pixels):
    if not self.page:raise Stop('请先搜索网页。')
    return await self.page.evaluate('(n)=>{let y=scrollY;scrollBy({top:n,behavior:"instant"});return scrollY-y}',pixels)
 async def go(self,kind,val):
    s=await self.snap()
    if kind=='nth' and self.onresults:
        if not 0<val<=len(self.results):raise Stop('没有这一条结果。')
        href=self.results[val-1][0]
        a1=self.page.locator('article a').nth(val-1)
        await a1.scroll_into_view_if_needed()
        if await a1.get_attribute('href')!=href:raise Stop('页面已变化。')
    elif kind=='nth':
        if not 0<val<=len(s['links']):raise Stop('没有这一条链接。')
        href=s['links'][val-1][0]
    else:
        matches={u for u,label in s['links'] if norm(val) in norm(label)}
        if len(matches)!=1:raise Stop('没有唯一匹配的可见链接，请换个标题。')
        href=matches.pop()
    if not public(href) or re.search('logout|signout|delete|checkout|payment|unsubscribe|authorize|download|remove|purchase',href,re.I):
        raise Stop('此链接不在只读浏览范围内。')
    fresh=await self.snap()
    if fresh['href']!=s['href'] or not any(link[0]==href for link in fresh['links']):raise Stop('链接已变化，请再看一下。')
    old=self.page
    new=await old.context.new_page()
    try:
        new.on('popup',lambda p:a.create_task(p.close()))
        await new.goto(href,wait_until='commit',timeout=10000)
        try:await new.wait_for_load_state('domcontentloaded',timeout=3500)
        except Exception:pass
        await a.sleep(.18)
        if not public(new.url):raise Stop('不能打开这个地址。')
        await new.evaluate(SNAP)
        self.page=new;self.onresults=False
    finally:
        await (old if self.page is new else new).close()
