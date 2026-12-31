import asyncio
import json
from types import SimpleNamespace
import unittest
from unittest.mock import AsyncMock, patch

from screen_observer import ScreenFrame, ScreenObserver


class ObserverTests(unittest.IsolatedAsyncioTestCase):
    async def asyncSetUp(self):
        self.focus = asyncio.Queue()
        self.requests = asyncio.Queue()
        self.events = asyncio.Queue()
        self.images = asyncio.Queue()
        self.check = {'key': 'window-1'}
        self.clock = 100.0
        self.observer = ScreenObserver(self.events.put, current=self.focus.get, local=self.local,
                                       allowed=lambda app: app in {'one', 'two'})
        self.enterContext(patch('screen_observer._INTERVAL', 0))
        self.enterContext(patch('screen_observer.time', SimpleNamespace(monotonic=lambda: self.clock)))
        self.addAsyncCleanup(self.observer.close)

    async def local(self, binary, op, app):
        self.requests.put_nowait((binary, op, app))
        if op == 'see':
            return await self.images.get()
        if op == 'check':
            return json.dumps(self.check)
        raise AssertionError(op)

    async def next_event(self):
        return await asyncio.wait_for(self.events.get(), 1)

    async def next_request(self):
        return await asyncio.wait_for(self.requests.get(), 1)

    async def start(self):
        self.observer.start()
        self.assertEqual(await self.next_event(), {'state': 'waiting', 'changes': 0})

    async def sample(self, *, app='one', key='window-1', signature='hash-1', **overrides):
        body = dict(key=key, hash=signature, image='/9j/AA==', w=640, h=480)
        body.update(overrides)
        self.images.put_nowait(json.dumps(body))
        self.focus.put_nowait(app)
        self.assertEqual(await self.next_request(), ('screen', 'see', app))

    async def test_opt_in_changes_and_status_privacy(self):
        self.focus.put_nowait('one')
        await asyncio.sleep(0)
        self.assertTrue(self.requests.empty())
        self.assertEqual(self.observer.status, {'state': 'off', 'changes': 0})
        self.focus.get_nowait()
        await self.start()
        await self.sample()
        self.assertEqual(await self.next_event(), {'state': 'observing', 'changes': 0})
        await self.sample(signature='hash-2')
        self.assertEqual(await self.next_event(), {'state': 'observing', 'changes': 1})
        await self.sample(signature='hash-2')
        self.assertTrue(self.events.empty())
        await self.sample(app='two', key='window-2', signature='hash-3')
        self.assertEqual(self.observer.status, {'state': 'observing', 'changes': 1})

    async def test_invalidates_cache_when_window_changes_or_locks(self):
        await self.start()
        await self.sample()
        await self.next_event()
        self.check = {'key': 'other-window'}
        self.assertIsNone(await self.observer.frame('one', 'window-1'))
        self.assertEqual(await self.next_request(), ('screen', 'check', 'one'))
        self.check = {'key': 'window-1'}
        self.assertIsNone(await self.observer.frame('one', 'window-1'))
        await self.sample()
        self.focus.put_nowait('locked')
        self.assertEqual(await self.next_event(), {'state': 'waiting', 'changes': 0})
        self.assertTrue(self.requests.empty())
        self.assertIsNone(await self.observer.frame('one', 'window-1'))

    async def test_secure_input_clears_the_previous_frame(self):
        await self.start()
        await self.sample()
        await self.next_event()
        self.images.put_nowait(json.dumps({'error': 'secure'}))
        self.focus.put_nowait('one')
        self.assertEqual(await self.next_request(), ('screen', 'see', 'one'))
        self.assertEqual(await self.next_event(), {'state': 'waiting', 'changes': 0})
        self.assertIsNone(await self.observer.frame('one', 'window-1'))

    async def test_stale_and_oversized_frames_are_rejected(self):
        await self.start()
        await self.sample()
        await self.next_event()
        sample = await self.observer.frame('one', 'window-1')
        self.assertEqual(sample.image, '/9j/AA==')
        self.assertEqual(await self.next_request(), ('screen', 'check', 'one'))
        self.clock += 3
        self.assertFalse(self.observer.is_current(sample))
        self.assertIsNone(await self.observer.frame('one', 'window-1'))
        self.assertTrue(self.requests.empty())
        await self.sample(image='A' * 1_500_001)
        self.assertEqual(await self.next_event(), {'state': 'unavailable', 'changes': 0})
        self.assertIsNone(await self.observer.frame('one', 'window-1'))

    async def test_sample_superseded_during_validation(self):
        await self.start()
        await self.sample()
        await self.next_event()
        original_local = self.observer._local
        entered, release = asyncio.Event(), asyncio.Event()

        async def slow_check(binary, op, app):
            if op == 'check':
                entered.set()
                await release.wait()
            return await original_local(binary, op, app)

        self.observer._local = slow_check
        read = asyncio.create_task(self.observer.frame('one', 'window-1'))
        await asyncio.wait_for(entered.wait(), 1)
        await self.sample(signature='new-pixels')
        await self.next_event()
        release.set()
        self.assertIsNone(await asyncio.wait_for(read, 1))

    async def test_close_cancels_capture_and_clears_status(self):
        await self.start()
        self.focus.put_nowait('one')
        self.assertEqual(await self.next_request(), ('screen', 'see', 'one'))
        task = self.observer._task
        await self.observer.close()
        self.assertTrue(task.cancelled())
        self.assertFalse(self.observer.enabled)
        self.assertIsNone(await self.observer.frame('one', 'window-1'))
        self.assertEqual(await self.next_event(), {'state': 'off', 'changes': 0})


class LensObserverTests(unittest.IsolatedAsyncioTestCase):
    async def asyncSetUp(self):
        import lens

        self.lens = lens
        self.front = 'fixture.app'
        self.cache = ScreenFrame(self.front, 'key', 'hash', 'cached-image', 0)
        self.observer = SimpleNamespace(enabled=True, frame=AsyncMock(return_value=self.cache),
                                        is_current=lambda frame: frame is self.cache, close=AsyncMock())
        self.talk = SimpleNamespace(observer=self.observer, cloud=True, visual=True, pointer=True,
                                    bound=None, plan=None, gen=1, ws=SimpleNamespace(closed=False),
                                    send=AsyncMock(), cloud_request=AsyncMock(), client=object())
        self.pixels = self.enterContext(patch.object(lens, 'pixels', AsyncMock(side_effect=self.local_pixels)))
        self.infer = self.enterContext(patch.object(lens, 'infer', AsyncMock(return_value='description')))
        self.enterContext(patch.object(lens, 'current', AsyncMock(return_value=self.front)))
        self.enterContext(patch.object(lens, 'visual_target', return_value=True))
        self.enterContext(patch.object(lens, 'speak', AsyncMock()))

    async def local_pixels(self, op, app):
        self.assertEqual(app, self.front)
        if op == 'check':
            return {'key': 'key'}
        self.assertEqual(op, 'see')
        return {'key': 'key', 'image': 'fresh-image'}

    async def test_explicit_read_uses_current_observation_without_binding_pointer(self):
        question = '这个页面讲了什么'
        await self.lens.handle(self.talk, question, ('read', None), None, 1)
        self.infer.assert_awaited_once_with(self.talk.client, 'cached-image', question, False)
        self.assertIsNone(self.talk.bound)
        self.assertTrue(all(call.args[0] == 'check' for call in self.pixels.await_args_list))

    async def test_read_refreshes_when_observation_changes_before_upload(self):
        self.observer.is_current = lambda frame: False
        await self.lens.handle(self.talk, '屏幕上有什么', ('read', None), None, 1)
        self.infer.assert_awaited_once_with(self.talk.client, 'fresh-image', '屏幕上有什么', False)

    async def test_window_change_before_upload_prevents_inference(self):
        self.pixels.side_effect = [{'key': 'key'}, {'key': 'other-window'}]
        with self.assertRaises(self.lens.Stop):
            await self.lens.handle(self.talk, '屏幕上有什么', ('read', None), None, 1)
        self.infer.assert_not_awaited()

    async def test_pointer_request_captures_fresh_pixels(self):
        self.talk.bound = (self.front, 'key')
        self.infer.return_value = (300, 300, 'fixture button')
        await self.lens.handle(self.talk, '点击按钮', ('link', '按钮'), None, 1)
        self.observer.frame.assert_not_awaited()
        self.infer.assert_awaited_once_with(self.talk.client, 'fresh-image', '点击按钮', True)

    async def test_local_only_observation_never_calls_cloud_inference(self):
        self.talk.cloud = self.talk.visual = False
        self.assertFalse(self.lens.routing(self.talk, '屏幕上有什么', ('read', None)))
        self.assertTrue(self.lens.routing(self.talk, '停止看屏', None))
        await self.lens.handle(self.talk, '停止看屏', None, None, 1)
        self.observer.close.assert_awaited_once()
        self.infer.assert_not_awaited()
        self.talk.cloud_request.assert_not_awaited()


if __name__ == '__main__':
    unittest.main()
