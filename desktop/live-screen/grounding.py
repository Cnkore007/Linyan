"""Resolve explicit, non-mutating navigation against the current window only."""
import asyncio as a
import base64
import json
import re
import time
from apps import norm
from commands import local
from webview import Stop

CLICK = re.compile(r'^(?:(?:麻烦|请|帮我|给我|现在|先|再|please)\s*)*(?:点击|点一下|点开|点|切换到|选中|选择|切到|click(?: on)? |select |tap )\s*(?:(?:左侧|右侧|顶部|上方|底部|左边|右边|边栏|侧边栏|工具栏|最上面)的?)*(.+?)\s*$',re.I)
SCROLL = re.compile(r'^(?:(?:麻烦|请|帮我|先|再|给我))?(?:(?:向|往)?([上下])(?:滚动?|滑动?|翻)(?:一下|一页|一屏|页)?|scroll(up|down)(?:onepage)?)$',re.I)
RISK = re.compile(r'^(?:是|好|好(?:的)?|确定|继续|完成|运行|清除|开启|开始|添加|选取|更新|应用|同意|确认|ok|yes|allow|continue|run|apply|open|add|accept|start|join|update)$|格式化|退订|抹掉|卸载|解锁|拒绝|连接|清理|同步|新建|更改|编辑|撤销|还原|录制|录音|拨打|erase|uninstall|connect|execute|record|restart|reject|discard|create|enable|disable|unlock|subscribe',re.I)

def split_goal(goal):
    # Only consume an explicit first clause. Anything else goes back to the planner.
    clauses = re.split(r'[,，。；;]\s*|(?:然后|接着|\s+and then\s+)',goal.strip(' 。.，,！!'),maxsplit=1,flags=re.I)
    clause=clauses[0].strip()
    rest=clauses[1].strip(' ，,') if len(clauses)>1 else ''
    rest=re.sub(r'^(?:然后|接着|并且|并)\s*','',rest)
    scroll=SCROLL.fullmatch(norm(clause))
    if scroll:return ('up' if scroll[1]=='上' or scroll[2]=='up' else 'down'),'',rest
    hit=CLICK.fullmatch(clause)
    if not hit:return None
    name=hit[1].strip(' 「」“”"‘’《》')
    if not name or len(name)>32 or re.search(r'[?？]|如何|怎么|是否|能否|如果|之前|之后|吗$|别|不要|避免|不想',goal):return None
    name=re.sub(r'(?:按钮|选项卡|标签页|选项|\s+button)$','',name,flags=re.I).strip(' 「」“”"‘’《》')
    if not name:return None
    if RISK.search(norm(name)):raise Stop('这个控件可能改变数据，已停下。')
    return 'click',name,rest

async def catalog(app):
    start=time.monotonic()
    try:
        result=json.loads(await a.wait_for(local('screen','catalog',app),.65))
        return app,start,result
    except (TimeoutError,ValueError,OSError):
        return app,start,{}

async def prepare():
    from desktop_loop import current,allowed
    app=await current()
    if allowed(app):return await catalog(app)

async def choose(surf,name,preload,*,roles=None):
    snapshot=await preload if preload else None
    if not snapshot or snapshot[0]!=surf.app or time.monotonic()-snapshot[1]>1.4:
        snapshot=await catalog(surf.app)
    data=snapshot[2]
    if data.get('key') and data['key']!=surf.key:raise Stop('预读后窗口已变化。')
    def match(items):
        key=norm(name)
        found=[i for i in items if (roles is None or i['role'] in roles) and norm(i['label'])==key and 6<i['x']<994 and 6<i['y']<994]
        if len(found)>1:raise Stop('发现多个同名目标，请补充位置。')
        return found[0] if found else None
    target=match(data.get('items',[]))
    if not target and roles is None:
        items=await surf.ocr()
        for item in items:
            # Icons are often returned as a separate symbol ahead of actual text.
            item['label']=re.sub(r'^[•◉○●ⓘ◆★▶①-⑳]+\s+','',item['label'])
        target=match(items)
        if target and target['confidence']<.65:
            # A weak OCR match is evidence for the planner only, never an action.
            surf.hint=target
            return None
    if not target:return None
    if RISK.search(norm(target['label'])):raise Stop('目标需要手动处理。')
    return target

def command(target):
    point=f"{target['x']} {target['y']}"
    if target['role']=='ocr':return point
    label=base64.b64encode(target['label'].encode()).decode()
    return point+' '+target['role']+' '+label
