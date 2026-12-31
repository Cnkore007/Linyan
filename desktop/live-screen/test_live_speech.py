"""Run with .venv/bin/python -m unittest -v test_live_speech from live-screen."""
from pathlib import Path
import unittest
from unittest.mock import patch

import numpy as np
import soundfile as sf

import asr_live
from speech import SAMPLE_RATE, Track, clause_cut, speak, speech_parts, trim_for_join


class SpeechTest(unittest.TestCase):
    def test_keeps_english_names_within_mandarin(self):
        parts = speech_parts('请用 Visual Studio Code 打开 TypeScript 5.0。')
        self.assertEqual([text for use_english, text in parts if use_english],
                         ['Visual Studio Code', 'TypeScript 5.0'])
        self.assertEqual(speech_parts('打开 12 个文件。'), [(False, '打开 12 个文件。')])

    def test_deepseek_keeps_the_mandarin_voice(self):
        with patch('speech.english.render') as english_voice, patch('speech.mandarin', return_value=np.ones(16, np.float32)) as mandarin_voice:
            self.assertTrue(speak('可以在浏览器里搜索 DeepSeek。'))
        english_voice.assert_not_called()
        mandarin_voice.assert_called_once_with('可以在浏览器里搜索 迪普西克。')

    def test_stream_clauses_preserve_periods_inside_names_and_numbers(self):
        sentence = 'Open example.com with TypeScript 5.0. '
        self.assertEqual(clause_cut(sentence, first=True), len(sentence) - 1)
        self.assertEqual(clause_cut('Try Dr. ', first=True), 0)
        self.assertEqual(clause_cut('Version 5.', first=True), 0)
        self.assertEqual(clause_cut('先打开文件。然后读一遍。', first=True), len('先打开文件。'))

    def test_recognizes_product_names_in_mixed_speech(self):
        for phrase, terms in (
            ('请用 Chrome 打开 GitHub，再看一下 pull request。', ('chrome', 'github', 'request')),
            ('请在 Visual Studio Code 里打开 TypeScript 文件。', ('visual studio code', 'typescript', '文件')),
            ('Open GitHub and check the latest pull request.', ('github', 'latest', 'request')),
        ):
            with self.subTest(phrase=phrase):
                samples = np.frombuffer(speak(phrase), dtype='<f4')
                self.assertGreater(len(samples), SAMPLE_RATE)
                result = asr_live.decode(samples).lower()
                for term in terms:
                    self.assertIn(term, result)

    def test_ignores_delayed_playback_and_keeps_barge_in(self):
        # Use the locally installed SenseVoice demo recordings when present.
        # The microphone input here is injected PCM with a simulated echo path.
        models = Path(__file__).resolve().parent / 'models'
        fixtures = {}
        for lang in ('zh', 'en'):
            path = next(models.glob(f'*/test_wavs/{lang}.wav'), None)
            if path is not None:
                samples, rate = sf.read(path, dtype='float32')
                self.assertEqual(rate, SAMPLE_RATE)
                fixtures[lang] = trim_for_join(samples)
        fixtures['short_zh'] = trim_for_join(np.frombuffer(speak('等一下。'), dtype='<f4'))
        fixtures['short_en'] = trim_for_join(np.frombuffer(speak('Hold on.'), dtype='<f4'))

        reference = np.frombuffer(speak(
            '你好，我是灵衍。现在我们可以边听边说。一段较长的回复可以试着在我说话的时候插一句，比如，等一下，我想换个话题。'
        ), dtype='<f4')
        offset = SAMPLE_RATE
        end = offset + max(map(len, fixtures.values())) + SAMPLE_RATE
        playback = np.resize(reference, ((end + 639) // 640) * 640)
        echo = np.pad(playback[:-1357] * .15, (1357, 0))
        reflection = np.pad(playback[:-988] * .10, (988, 0)) + np.pad(playback[:-1888] * .06, (1888, 0))
        self.assertIsNone(self.first_onset(echo, playback))
        self.assertIsNone(self.first_onset(echo + reflection, playback))

        for lang, clip in fixtures.items():
            with self.subTest(lang=lang):
                microphone = np.pad(clip, (offset, len(playback) - offset - len(clip)))
                quiet = self.first_onset(microphone, np.zeros_like(playback))
                overlap = self.first_onset(microphone + echo, playback)
                self.assertIsNotNone(quiet)
                self.assertIsNotNone(overlap)
                self.assertGreaterEqual(overlap, offset)
                self.assertLessEqual(overlap - quiet, int(.40 * SAMPLE_RATE))
                if lang.startswith('short_'):
                    softer = self.first_onset(microphone * .5 + echo, playback)
                    self.assertIsNotNone(softer)
                    self.assertGreaterEqual(softer, offset)
                    self.assertLessEqual(softer - quiet, int(.55 * SAMPLE_RATE))

    @staticmethod
    def first_onset(microphone, playback):
        track = Track()
        for position in range(0, len(microphone), 640):
            stop = position + 640
            track.tick(microphone[position:stop], playback[position:stop])
            if track.onset:
                return stop
        return None


if __name__ == '__main__':
    unittest.main()
