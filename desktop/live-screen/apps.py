import json,re,unicodedata
from pathlib import Path
rows=json.loads(Path(__file__).with_name('apps.json').read_text())
zh="""Google Chrome|浏览器|谷歌浏览器|Chrome|谷歌Chrome|谷歌|克罗姆|克隆姆
Safari|苹果浏览器|Safari浏览器|萨法里
App Store|应用商店|苹果商店
Apps|应用程序|启动台
Automator|自动操作
Books|图书
Calculator|计算器
Calendar|日历
Chess|国际象棋
Clock|时钟|闹钟
Contacts|通讯录|联系人
Dictionary|词典|辞典|字典
FaceTime|面容通话
FindMy|查找
Font Book|字体册
Freeform|无边记
Games|游戏
Home|家庭
Image Capture|图像捕捉
Image Playground|图乐园
Journal|手记|日记
Mail|邮件|邮箱
Maps|地图|苹果地图
Messages|信息|短信
Mission Control|调度中心
Music|音乐|苹果音乐
News|新闻
Notes|备忘录|笔记
Passwords|密码管理器|密码
Phone|电话
Photo Booth|照片亭
Photos|照片|相册
Podcasts|播客
Preview|预览
QuickTime Player|视频播放器|QuickTime
Reminders|提醒事项|提醒
Shortcuts|快捷指令
Siri AI|智能助手
Siri|语音助手
Stickies|便笺|便签
Stocks|股市|股票
System Settings|系统设置|设置
TV|电视
TextEdit|文本编辑|文本编辑器
Time Machine|时间机器
Tips|提示
Activity Monitor|活动监视器|任务管理器
AirPort Utility|机场实用工具
Audio MIDI Setup|音频MIDI设置
Bluetooth File Exchange|蓝牙文件交换
ColorSync Utility|色彩同步实用工具
Console|控制台
Digital Color Meter|数码测色计
Disk Utility|磁盘工具
Grapher|图形计算器
Magnifier|放大镜
Migration Assistant|迁移助理
Print Center|打印中心
Screen Sharing|屏幕共享
Screenshot|截屏工具|截屏
Script Editor|脚本编辑器
System Information|系统信息
Terminal|终端|命令行
VoiceOver Utility|旁白实用工具
VoiceMemos|语音备忘录|录音机
Weather|天气
iPhone Mirroring|手机镜像|苹果手机镜像|iPhone镜像
Finder|访达|文件管理器"""
extra={i.split('|')[0]:i.split('|')[1:] for i in zh.splitlines()}
def norm(s):return re.sub(r'[\s，。！？!?,.、：:]','',unicodedata.normalize('NFKC',s)).casefold()
names={};labels={};active=set();special=set();unavailable=set();ambiguous=set()
for r in rows:
    key=r['id'];short=r['name'];a=extra.get(short,[])
    labels[key]=(a[0] if a else short)
    for s in [short,*a]:
        name=norm(s)
        if name in ambiguous:continue
        if name in names and names[name]!=key:
            ambiguous.add(name);names.pop(name);continue
        names[name]=key
    if not r['executable'] or not r['registered']:unavailable.add(key)
    elif r['agent'] or short in {'Migration Assistant','Passwords','Time Machine','Mission Control','Screen Sharing','Photo Booth','Terminal','Script Editor','Automator','Disk Utility','Console','iPhone Mirroring','FaceTime','Phone'}:special.add(key)
    else:active.add(key)
chrome='com.google.Chrome'
def match(raw):
    s=norm(raw)
    if s in ('回到灵衍','回到灵演','回到灵眼','回到浏览器','切回浏览器','回到谷歌浏览器','切回谷歌浏览器'):return ('activate',chrome)
    m=re.fullmatch(r'(?:麻烦|请)?(?:你)?(?:帮我|给我|为我)?(打开一下|帮忙打开|打开|启动|切到|切换到|切回|回到|隐藏)(.+?)(?:应用程序|应用|软件)?',s)
    if not m:return
    target=names.get(m[2])
    if not target:return
    if m[1]=='隐藏':return ('hide',target) if target!=chrome else None
    return ('activate',target)
if __name__=='__main__':
 print(len(rows),len(active),len(special),len(unavailable))
 for r in rows:
    for name in [r['name'],*extra.get(r['name'],[])]:
        assert match('打开'+name)==('activate',r['id']),(r['name'],name)
        assert match('请帮我切换到'+name)==('activate',r['id'])
        assert not match('不要打开'+name)
        assert not match('打开'+name+'再发邮件')
 print('aliases verified',len(names))
