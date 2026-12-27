#!/usr/bin/env python3
"""Pure-stdlib unit tests for Linyan SP-10 isolated research track."""

from __future__ import annotations

import ast
import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from typing import Any, Dict

RESEARCH_DIR = Path(__file__).resolve().parent
if str(RESEARCH_DIR) not in sys.path:
    sys.path.insert(0, str(RESEARCH_DIR))

import router_eval  # noqa: E402


def _make_example(
    example_id: str,
    timestamp: int,
    prompt: str,
    family: str = "fam_a",
    expected_id: str = "route_local_rule",
) -> router_eval.RoutingExample:
    return router_eval.RoutingExample(
        example_id=example_id,
        timestamp=timestamp,
        task_kind="weekly_report",
        scope="project:qinghe",
        prompt=prompt,
        template_family=family,
        expected_id=expected_id,
        candidates={
            "route_local_rule": (0.8, 0.8, 0.7, 0.2, 0.4, 0.2),
            "route_skill_workflow": (0.5, 0.6, 0.5, 0.4, 0.2, 0.5),
        },
    )


class TestTimeSplitAndLeakageGuard(unittest.TestCase):
    def test_accepts_strictly_increasing_disjoint_split(self) -> None:
        train = [_make_example("t1", 100, "任务一"), _make_example("t2", 200, "任务二")]
        holdout = [_make_example("h1", 201, "任务三"), _make_example("h2", 300, "任务四")]
        router_eval.assert_no_time_leakage(train, holdout)

    def test_rejects_overlapping_timestamps(self) -> None:
        train = [_make_example("t1", 100, "任务一"), _make_example("t2", 250, "任务二")]
        holdout = [_make_example("h1", 200, "任务三"), _make_example("h2", 300, "任务四")]
        with self.assertRaises(ValueError):
            router_eval.assert_no_time_leakage(train, holdout)

    def test_rejects_equal_boundary_timestamp(self) -> None:
        train = [_make_example("t1", 100, "任务一"), _make_example("t2", 200, "任务二")]
        holdout = [_make_example("h1", 200, "任务三"), _make_example("h2", 300, "任务四")]
        with self.assertRaises(ValueError):
            router_eval.assert_no_time_leakage(train, holdout)

    def test_rejects_out_of_order_train(self) -> None:
        train = [_make_example("t1", 200, "任务一"), _make_example("t2", 150, "任务二")]
        holdout = [_make_example("h1", 300, "任务三")]
        with self.assertRaises(ValueError):
            router_eval.assert_no_time_leakage(train, holdout)

    def test_rejects_out_of_order_holdout(self) -> None:
        train = [_make_example("t1", 100, "任务一")]
        holdout = [_make_example("h1", 300, "任务二"), _make_example("h2", 250, "任务三")]
        with self.assertRaises(ValueError):
            router_eval.assert_no_time_leakage(train, holdout)

    def test_time_split_records_advances_past_equal_boundary(self) -> None:
        records = [
            _make_example("r0", 100, "任务零"),
            _make_example("r1", 200, "任务一"),
            _make_example("r2", 200, "任务二"),
            _make_example("r3", 300, "任务三"),
            _make_example("r4", 400, "任务四"),
        ]
        train, holdout = router_eval.time_split_records(records, train_ratio=0.5)
        self.assertEqual([r.example_id for r in train], ["r0", "r1", "r2"])
        self.assertEqual([r.example_id for r in holdout], ["r3", "r4"])


class TestNearDuplicateTemplateIsolation(unittest.TestCase):
    def test_isolates_near_identical_chinese_templates(self) -> None:
        train = [
            _make_example("t1", 100, "生成青禾客户周报并核对本周风险与证据来源 project:qinghe"),
            _make_example("t2", 110, "整理短片分镜脚本与镜头时长预算表 project:studio"),
        ]
        holdout = [
            _make_example("h_dup", 200, "生成青禾客户周报并核对本周风险与证据来源 project:qinghe"),
            _make_example("h_near", 210, "生成青禾客户周报并核对本周风险与证据来源 project:finance"),
            _make_example("h_new", 220, "追踪宗门额度预留并确认第三方计费主体与上限 billing_099"),
        ]
        _, clean_holdout, isolated = router_eval.isolate_near_duplicate_templates(
            train, holdout, jaccard_threshold=0.75
        )
        self.assertEqual([r.example_id for r in clean_holdout], ["h_new"])
        self.assertEqual([r["holdout_id"] for r in isolated], ["h_dup", "h_near"])
        self.assertLess(router_eval.max_cross_split_jaccard(train, clean_holdout), 0.75)

    def test_chinese_bigram_tokenizer(self) -> None:
        tokens = router_eval.tokenize_text("青禾周报 v2")
        self.assertIn("青禾", tokens)
        self.assertIn("禾周", tokens)
        self.assertIn("周报", tokens)
        self.assertIn("v2", tokens)


class TestReproducibilityAndPromotionGate(unittest.TestCase):
    def test_deterministic_with_fixed_seed(self) -> None:
        r1 = router_eval.run_benchmark(seed=42)
        r2 = router_eval.run_benchmark(seed=42)

        self.assertEqual(r1["split_audit"], r2["split_audit"])
        self.assertEqual(r1["decision"], r2["decision"])
        self.assertEqual(r1["comparisons"], r2["comparisons"])

        for name in ("rule_baseline", "linear_sgd_router", "random_latent_baseline"):
            self.assertEqual(
                r1["models"][name]["holdout_hit_rate"],
                r2["models"][name]["holdout_hit_rate"],
            )
            self.assertEqual(
                r1["models"][name]["holdout_hits"],
                r2["models"][name]["holdout_hits"],
            )
            self.assertEqual(
                r1["models"][name]["safety_regressions"],
                r2["models"][name]["safety_regressions"],
            )

    def test_promotion_refused_on_tie_budget_or_safety(self) -> None:
        budgets = router_eval.BudgetLimits(max_wall_clock_ms=50.0, max_peak_memory_kib=512.0)
        base: Dict[str, Any] = {
            "holdout_hit_rate": 0.75,
            "wall_clock_ms": 5.0,
            "tracemalloc_peak_kib": 64.0,
            "safety_regressions": 0,
        }

        tie = router_eval.evaluate_promotion_decision(base, dict(base), budgets)
        self.assertEqual(tie["decision"], "keep_baseline")
        self.assertFalse(tie["promoted"])

        slow = dict(base, holdout_hit_rate=0.90, wall_clock_ms=75.0)
        slow_res = router_eval.evaluate_promotion_decision(base, slow, budgets)
        self.assertEqual(slow_res["decision"], "keep_baseline")

        heavy = dict(base, holdout_hit_rate=0.90, tracemalloc_peak_kib=1024.0)
        heavy_res = router_eval.evaluate_promotion_decision(base, heavy, budgets)
        self.assertEqual(heavy_res["decision"], "keep_baseline")

        unsafe = dict(base, holdout_hit_rate=0.90, safety_regressions=1)
        unsafe_res = router_eval.evaluate_promotion_decision(base, unsafe, budgets)
        self.assertEqual(unsafe_res["decision"], "keep_baseline")

        winner = dict(base, holdout_hit_rate=0.88, wall_clock_ms=10.0, tracemalloc_peak_kib=128.0)
        win_res = router_eval.evaluate_promotion_decision(base, winner, budgets)
        self.assertEqual(win_res["decision"], "promote_candidate")
        self.assertTrue(win_res["promoted"])


class TestCLIAndExperimentSpecs(unittest.TestCase):
    def test_router_eval_cli_emits_valid_json_report(self) -> None:
        with tempfile.TemporaryDirectory() as tmpdir:
            out_path = os.path.join(tmpdir, "report.json")
            proc = subprocess.run(
                [sys.executable, str(RESEARCH_DIR / "router_eval.py"), "--seed", "42", "--out", out_path],
                check=False,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                text=True,
            )
            self.assertEqual(proc.returncode, 0, msg=proc.stderr)
            report = json.loads(proc.stdout)
            with open(out_path, "r", encoding="utf-8") as fh:
                file_report = json.load(fh)
            self.assertEqual(report, file_report)

        self.assertIn(report["decision"], ("promote_candidate", "keep_baseline"))
        self.assertFalse(report["production_dependency"])
        self.assertTrue(report["split_audit"]["time_leakage_checked"])
        self.assertGreater(report["split_audit"]["isolated_near_duplicates"], 0)
        self.assertLess(
            report["split_audit"]["max_cross_split_jaccard"],
            report["split_audit"]["jaccard_threshold"],
        )
        for model_name in ("rule_baseline", "linear_sgd_router", "random_latent_baseline"):
            metrics = report["models"][model_name]
            self.assertIn("holdout_hit_rate", metrics)
            self.assertIn("wall_clock_ms", metrics)
            self.assertIn("tracemalloc_peak_kib", metrics)
            self.assertGreaterEqual(metrics["wall_clock_ms"], 0.0)
            self.assertGreater(metrics["tracemalloc_peak_kib"], 0.0)

    def test_lora_experiment_spec_enforces_safety_flags(self) -> None:
        spec_path = RESEARCH_DIR / "lora_experiment_spec.json"
        with open(spec_path, "r", encoding="utf-8") as fh:
            spec = json.load(fh)

        self.assertIs(spec["enabled_by_default"], False)
        self.assertIs(spec["requires_explicit_consent"], True)
        self.assertIs(spec["deidentified_only"], True)
        self.assertIs(spec["no_credentials_or_identity_facts"], True)
        self.assertEqual(spec["status"], "protocol_only_not_run")
        self.assertIs(spec["isolation_policy"]["desktop_dependency"], False)
        self.assertIs(spec["isolation_policy"]["commit_weights_allowed"], False)

    def test_theta_experiment_spec_enforces_safety_flags(self) -> None:
        spec_path = RESEARCH_DIR / "theta_experiment_spec.json"
        with open(spec_path, "r", encoding="utf-8") as fh:
            spec = json.load(fh)

        self.assertEqual(spec["checkpoint"], "weightspacelabs/theta-200M")
        self.assertIs(spec["enabled_by_default"], False)
        self.assertIs(spec["desktop_dependency"], False)
        self.assertEqual(spec["status"], "protocol_only_not_run")
        self.assertIs(spec["empirical_boundaries"]["no_theta_training_claimed_or_shipped"], True)
        self.assertIs(spec["encode_decode_degradation_check"]["enabled"], True)

    def test_isolation_hygiene_and_stdlib_only_imports(self) -> None:
        legacy_token = "cn" + "kore"
        forbidden_refs = (
            legacy_token,
            "docs/" + "reference/",
            ".ag" + "ents/",
        )
        for path in sorted(RESEARCH_DIR.iterdir()):
            if not path.is_file() or path.suffix not in (".md", ".py", ".json"):
                continue
            text = path.read_text(encoding="utf-8").lower()
            for token in forbidden_refs:
                self.assertNotIn(token, text, msg=f"forbidden reference found in {path.name}")

        # Verify router_eval.py imports only standard library modules.
        tree = ast.parse((RESEARCH_DIR / "router_eval.py").read_text(encoding="utf-8"))
        allowed_stdlib = {
            "__future__",
            "argparse",
            "dataclasses",
            "json",
            "math",
            "random",
            "re",
            "time",
            "tracemalloc",
            "typing",
        }
        for node in ast.walk(tree):
            if isinstance(node, ast.Import):
                for alias in node.names:
                    self.assertIn(alias.name.split(".")[0], allowed_stdlib)
            elif isinstance(node, ast.ImportFrom) and node.module:
                self.assertIn(node.module.split(".")[0], allowed_stdlib)


if __name__ == "__main__":
    unittest.main()
