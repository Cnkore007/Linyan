import asyncio
import base64
from types import SimpleNamespace
import unittest
from unittest.mock import AsyncMock, Mock, patch

import commands
import desktop_loop as desktop
from webview import Stop


TEXT_EDIT = 'com.apple.TextEdit'
CALCULATOR = 'com.apple.calculator'


def session(**options):
    fields = dict(general=True, gen=3, frames=[], bound=None, catalog=None,
                  decode_start=0, pause_ms=0, send=AsyncMock(), cancel=Mock(),
                  ws=SimpleNamespace(closed=False, close=AsyncMock()))
    fields.update(options)
    return SimpleNamespace(**fields)


class TaskTests(unittest.TestCase):
    def test_preserves_literal_text_and_only_explicit_app_switches(self):
        steps = desktop.task_steps('在文本编辑里输入“计算器，然后回来”，再切换到计算器')
        self.assertEqual([(step.app, step.value) for step in steps],
                         [(TEXT_EDIT, '计算器，然后回来'), (CALCULATOR, None)])
        steps = desktop.task_steps('type "hello and then 你好" into Notes and then switch to Calculator')
        self.assertEqual((steps[0].app, steps[0].value, steps[0].field),
                         (None, 'hello and then 你好', 'Notes'))
        self.assertEqual(steps[1].app, CALCULATOR)

    def test_rejects_later_unsafe_clause_during_preflight(self):
        for text in ['打开文本编辑然后启动终端', '打开计算器然后点击清空',
                     'type "API key"', 'type "line\nbreak"', '输入“没有结束']:
            with self.subTest(text=text), self.assertRaises(Stop):
                desktop.task_steps(text)

    def test_vision_cannot_switch_apps_insert_text_or_press_risky_controls(self):
        for out in ['{"act":"switch","app":"com.apple.TextEdit"}',
                    '{"act":"type","text":"hello"}',
                    '{"act":"click","targets":[["Empty Trash",500,500]]}']:
            with self.subTest(out=out), self.assertRaises(Stop):
                desktop.parse_result(out, [])


class DesktopTests(unittest.IsolatedAsyncioTestCase):
    async def test_explicit_chrome_launch_uses_only_local_handoff(self):
        chrome = 'com.google.Chrome'
        with patch.dict(desktop.names, {'chrome': chrome, '克罗姆': chrome}), \
             patch.object(desktop, 'active', desktop.active | {chrome}), \
             patch.dict(desktop.labels, {chrome: '浏览器'}):
            for phrase in ('打开 Chrome', '帮忙打开 Chrome', '打开 Chrome 应用', '打开克罗姆'):
                with self.subTest(phrase=phrase), \
                     patch.object(desktop, 'local', AsyncMock(return_value='active')) as helper, \
                     patch.object(desktop, 'current', AsyncMock(side_effect=[CALCULATOR, chrome])), \
                     patch.object(desktop, 'Surface') as surface, \
                     patch.object(desktop, 'speak', AsyncMock()) as reply:
                    await desktop.handle(session(), phrase, 3, None, Mock())
                    self.assertEqual(helper.await_args.args[:4], ('desk', 'switch', chrome, CALCULATOR))
                    surface.assert_not_called()
                    reply.assert_awaited_once_with(unittest.mock.ANY, 3, '已切到浏览器。')

    async def test_chrome_address_search_passes_only_the_query_to_native_helper(self):
        chrome = 'com.google.Chrome'
        with patch.dict(desktop.names, {'chrome': chrome}), \
             patch.object(desktop, 'active', desktop.active | {chrome}), \
             patch.object(desktop, 'local', AsyncMock(return_value='opened')) as helper, \
             patch.object(desktop, 'current', AsyncMock(side_effect=[CALCULATOR, chrome])), \
             patch.object(desktop, 'Surface') as surface, \
             patch.object(desktop, 'speak', AsyncMock()):
            await desktop.handle(session(), '打开 Chrome 后在输入栏里搜索谷歌', 3, None, Mock())
        self.assertEqual(helper.await_args.args[:5], ('desk', 'search', chrome, CALCULATOR, '-'))
        self.assertEqual(helper.await_args.kwargs, {'input_data': '谷歌'.encode()})
        surface.assert_not_called()
        with self.assertRaisesRegex(Stop, '搜索词'):
            desktop.task_steps('在输入栏里搜索我的 API key')

    async def test_read_only_retry_is_pinned_to_the_first_window(self):
        surface = desktop.Surface(TEXT_EDIT, read_only=True)
        first = Mock(stdin=Mock(), wait=AsyncMock())
        second = Mock(stdin=Mock(), communicate=AsyncMock())
        requests = [{'window_key': 'first-window'}, desktop.ScreenStop('frame_timeout'),
                    desktop.ScreenStop('changed')]
        with patch.object(desktop.a, 'create_subprocess_exec', AsyncMock(side_effect=[first, second])) as launch, \
             patch.object(surface, 'request', AsyncMock(side_effect=requests)):
            with self.assertRaises(desktop.ScreenStop) as error:
                await surface.__aenter__()
        self.assertEqual(error.exception.code, 'changed')
        self.assertEqual(launch.await_args.args, ('./screen', 'surface-read', TEXT_EDIT, 'first-window'))
        first.kill.assert_called_once_with()

    async def test_read_screen_reports_snapshot_and_rejects_actions(self):
        for plan in [('done', '看到了测试窗口。'), ('click', [('按钮', 300, 300)])]:
            with self.subTest(plan=plan):
                talk = session(cloud_request=AsyncMock())
                surface = SimpleNamespace(key='test', hint=None, request=AsyncMock(return_value={'ok': True}))
                ctx = AsyncMock()
                ctx.__aenter__.return_value = surface
                with patch.object(desktop, 'Surface', return_value=ctx) as open_surface, \
                     patch.object(desktop, 'preview', AsyncMock()), \
                     patch.object(desktop, 'guarded_infer', AsyncMock(return_value=plan)), \
                     patch.object(desktop, 'fast', AsyncMock()) as action:
                    if plan[0] == 'done':
                        self.assertEqual(await desktop.operate(talk, 3, TEXT_EDIT, '看看屏幕', Mock()), plan[1])
                    else:
                        with self.assertRaisesRegex(Stop, '画面的描述'):
                            await desktop.operate(talk, 3, TEXT_EDIT, '看看屏幕', Mock())
                open_surface.assert_called_once_with(TEXT_EDIT, read_only=True)
                surface.request.assert_awaited_once_with('guard')
                action.assert_not_awaited()

    async def test_screen_reports_missing_window_separately_from_window_change(self):
        for code, message in [('window', '没有可读取的窗口'), ('focus', '前台应用已切换'),
                              ('changed', '目标窗口已切换或调整大小'), ('self', '灵衍在前台')]:
            with self.subTest(code=code):
                surface = desktop.Surface(TEXT_EDIT)
                surface.p = SimpleNamespace(stdout=SimpleNamespace(readline=AsyncMock(
                    return_value=('{"error":"'+code+'"}').encode())))
                with self.assertRaisesRegex(desktop.ScreenStop, message) as error:
                    await surface.request(None)
                self.assertEqual(error.exception.code, code)

    async def test_failed_app_switch_does_not_start_later_step(self):
        talk = session()
        steps = desktop.task_steps('打开文本编辑，然后输入“hello”')
        with patch.object(desktop, 'local', AsyncMock(return_value='blocked')) as helper, \
             patch.object(desktop, 'focused_type', AsyncMock()) as insert:
            with self.assertRaises(Stop):
                await desktop.run_steps(talk, 3, CALCULATOR, steps, Mock())
        self.assertEqual(helper.await_args.args[:4], ('desk', 'switch', TEXT_EDIT, CALCULATOR))
        insert.assert_not_awaited()

    async def test_cancellation_during_app_switch_stops_later_step(self):
        talk = session()
        steps = desktop.task_steps('打开文本编辑，然后输入“hello”')

        async def interrupt(*args):
            talk.gen += 1
            return 'active'

        with patch.object(desktop, 'local', interrupt), \
             patch.object(desktop, 'focused_type', AsyncMock()) as insert:
            with self.assertRaises(asyncio.CancelledError):
                await desktop.run_steps(talk, 3, CALCULATOR, steps, Mock())
        insert.assert_not_awaited()

    async def test_stale_window_stops_remaining_task(self):
        talk = session(bound=(TEXT_EDIT, 'old-key'))
        steps = desktop.task_steps('输入“hello”')
        with patch.object(desktop, 'local', AsyncMock(return_value='{"key":"other"}')), \
             patch.object(desktop, 'focused_type', AsyncMock()) as insert:
            with self.assertRaises(Stop):
                await desktop.run_steps(talk, 3, TEXT_EDIT, steps, Mock(), ('已点击。',))
        insert.assert_not_awaited()

    async def test_typing_checks_focused_editor_and_native_verification(self):
        step = desktop.task_steps('输入“你好 world”')[0]
        for editor, result, should_dispatch, should_succeed in [
            ({}, {}, False, False),
            ({'editor': ''}, {'sent': 1, 'route': 'screen'}, True, False),
            ({'editor': ''}, {'sent': 1, 'route': 'ax-type'}, True, True),
        ]:
            with self.subTest(editor=editor, result=result):
                surf = SimpleNamespace(key='test', pic={'image': '', **editor},
                                       frame=AsyncMock(return_value=result))
                ctx = AsyncMock()
                ctx.__aenter__.return_value = surf
                with patch.object(desktop, 'Surface', return_value=ctx):
                    if should_succeed:
                        msg = await desktop.focused_type(session(), 3, TEXT_EDIT, step, Mock())
                        self.assertEqual(msg, '已输入文字。')
                    else:
                        with self.assertRaises(Stop):
                            await desktop.focused_type(session(), 3, TEXT_EDIT, step, Mock())
                if should_dispatch:
                    surf.frame.assert_awaited_once_with('type '+base64.b64encode(step.value.encode()).decode())
                else:
                    surf.frame.assert_not_awaited()

    async def test_local_takeover_stops_pending_vision_request(self):
        cancelled = asyncio.Event()

        async def infer(*args):
            try:
                await asyncio.Event().wait()
            finally:
                cancelled.set()

        surf = SimpleNamespace(pic={}, request=AsyncMock(side_effect=Stop('takeover')))
        with patch.object(desktop, 'infer', infer):
            with self.assertRaisesRegex(Stop, 'takeover'):
                await desktop.guarded_infer(session(client=None), 3, surf, 'read', [], None)
        self.assertTrue(cancelled.is_set())
        surf.request.assert_awaited_once_with('guard')

    async def test_voice_only_walks_apps_and_secure_input_ends_session(self):
        talk = session(general=False, visual=False, control=False, web_enabled=False, allowed={CALCULATOR})
        states = AsyncMock(side_effect=[CALCULATOR, TEXT_EDIT, 'secure'])
        with patch.object(commands, 'current', states), patch.object(commands.a, 'sleep', AsyncMock()):
            await commands.watch(talk)
        self.assertEqual(states.await_count, 3)
        talk.cancel.assert_called_once_with()
        talk.ws.close.assert_awaited_once_with(code=4001, message=b'scope')


if __name__ == '__main__':
    unittest.main()
