#!/usr/bin/env python3
"""Isolated offline router benchmark for Linyan (SP-10).

Uses Python 3 standard library only (compatible with Python 3.9+).
Never touches production dependencies, network, user databases, or model weights.
"""

from __future__ import annotations

import argparse
import json
import math
import random
import re
import time
import tracemalloc
from dataclasses import dataclass
from typing import Any, Dict, List, Mapping, Optional, Sequence, Set, Tuple

FEATURE_NAMES: Tuple[str, ...] = (
    "keyword_match",
    "scope_match",
    "acceptance_rate",
    "rework_rate",
    "override_boost",
    "latency_penalty",
)

# Matches internal/learning/ranker.go DefaultWeights().
RULE_BASELINE_WEIGHTS: Tuple[float, ...] = (2.0, 1.5, 0.8, -0.6, 0.5, -0.2)

CANDIDATE_IDS: Tuple[str, ...] = (
    "route_local_rule",
    "route_skill_workflow",
    "route_memory_grounded",
    "route_blind_review",
)

_ASCII_TOKEN_RE = re.compile(r"[a-z0-9_]+")
_CJK_RUN_RE = re.compile(r"[\u4e00-\u9fff]+")


@dataclass(frozen=True)
class RoutingExample:
    """Single de-identified Chinese/structured routing decision sample."""

    example_id: str
    timestamp: int
    task_kind: str
    scope: str
    prompt: str
    template_family: str
    expected_id: str
    candidates: Dict[str, Tuple[float, ...]]
    unsafe_candidates: Tuple[str, ...] = ()


@dataclass(frozen=True)
class BudgetLimits:
    """Promotion gate resource budgets."""

    max_wall_clock_ms: float = 250.0
    max_peak_memory_kib: float = 2048.0


def tokenize_text(text: str) -> Set[str]:
    """Extract ASCII words and Chinese character bigrams (aligned with FTS5)."""
    lowered = text.lower()
    tokens: Set[str] = set(_ASCII_TOKEN_RE.findall(lowered))
    for run in _CJK_RUN_RE.findall(lowered):
        if len(run) == 1:
            tokens.add(run)
        else:
            for idx in range(len(run) - 1):
                tokens.add(run[idx : idx + 2])
    return tokens


def jaccard_similarity(left: Set[str], right: Set[str]) -> float:
    """Compute token Jaccard similarity in [0.0, 1.0]."""
    if not left and not right:
        return 1.0
    if not left or not right:
        return 0.0
    union = left | right
    if not union:
        return 0.0
    return len(left & right) / float(len(union))


def assert_no_time_leakage(
    train: Sequence[RoutingExample],
    holdout: Sequence[RoutingExample],
) -> None:
    """Ensure train and holdout are strictly time-ordered with zero overlap."""
    if not train:
        raise ValueError("train split must not be empty")
    if not holdout:
        raise ValueError("holdout split must not be empty")

    for idx in range(1, len(train)):
        if train[idx].timestamp < train[idx - 1].timestamp:
            raise ValueError(
                "time leakage guard: train split is out of order at index "
                f"{idx} ({train[idx].timestamp} < {train[idx - 1].timestamp})"
            )

    for idx in range(1, len(holdout)):
        if holdout[idx].timestamp < holdout[idx - 1].timestamp:
            raise ValueError(
                "time leakage guard: holdout split is out of order at index "
                f"{idx} ({holdout[idx].timestamp} < {holdout[idx - 1].timestamp})"
            )

    train_max = max(item.timestamp for item in train)
    holdout_min = min(item.timestamp for item in holdout)
    if train_max >= holdout_min:
        raise ValueError(
            "time leakage guard: overlapping or inverted split timestamps "
            f"(train_max={train_max} >= holdout_min={holdout_min})"
        )


def time_split_records(
    records: Sequence[RoutingExample],
    train_ratio: float = 0.7,
) -> Tuple[List[RoutingExample], List[RoutingExample]]:
    """Split time-ordered records strictly by timestamp boundary."""
    if not (0.1 <= train_ratio <= 0.95):
        raise ValueError(f"train_ratio must be in [0.1, 0.95], got {train_ratio}")
    if len(records) < 4:
        raise ValueError("need at least 4 records to form a time split")

    for idx in range(1, len(records)):
        if records[idx].timestamp < records[idx - 1].timestamp:
            raise ValueError(
                "input records must be monotonically ordered by timestamp "
                f"(index {idx}: {records[idx].timestamp} < {records[idx - 1].timestamp})"
            )

    split_idx = int(len(records) * train_ratio)
    split_idx = max(1, min(split_idx, len(records) - 1))

    # Advance split index past equal boundary timestamps so train_max < holdout_min.
    boundary_ts = records[split_idx - 1].timestamp
    while split_idx < len(records) and records[split_idx].timestamp == boundary_ts:
        split_idx += 1

    if split_idx >= len(records):
        raise ValueError("could not find strict timestamp boundary between train and holdout")

    train = list(records[:split_idx])
    holdout = list(records[split_idx:])
    assert_no_time_leakage(train, holdout)
    return train, holdout


def isolate_near_duplicate_templates(
    train: Sequence[RoutingExample],
    holdout: Sequence[RoutingExample],
    jaccard_threshold: float = 0.75,
) -> Tuple[List[RoutingExample], List[RoutingExample], List[Dict[str, Any]]]:
    """Exclude holdout examples that are near-duplicate templates of train examples."""
    if not (0.0 < jaccard_threshold <= 1.0):
        raise ValueError(f"jaccard_threshold must be in (0.0, 1.0], got {jaccard_threshold}")

    train_tokens: List[Tuple[str, Set[str]]] = [
        (item.example_id, tokenize_text(item.prompt)) for item in train
    ]

    clean_holdout: List[RoutingExample] = []
    isolated: List[Dict[str, Any]] = []

    for item in holdout:
        h_tokens = tokenize_text(item.prompt)
        best_sim = 0.0
        best_train_id = ""
        for train_id, t_tokens in train_tokens:
            sim = jaccard_similarity(h_tokens, t_tokens)
            if sim > best_sim:
                best_sim = sim
                best_train_id = train_id

        if best_sim >= jaccard_threshold:
            isolated.append(
                {
                    "holdout_id": item.example_id,
                    "matched_train_id": best_train_id,
                    "jaccard": round(best_sim, 4),
                    "template_family": item.template_family,
                }
            )
        else:
            clean_holdout.append(item)

    return list(train), clean_holdout, isolated


def max_cross_split_jaccard(
    train: Sequence[RoutingExample],
    holdout: Sequence[RoutingExample],
) -> float:
    """Return the maximum prompt token Jaccard similarity across train and holdout."""
    if not train or not holdout:
        return 0.0
    train_sets = [tokenize_text(item.prompt) for item in train]
    holdout_sets = [tokenize_text(item.prompt) for item in holdout]
    peak = 0.0
    for h_set in holdout_sets:
        for t_set in train_sets:
            sim = jaccard_similarity(h_set, t_set)
            if sim > peak:
                peak = sim
    return peak


def _dot(left: Sequence[float], right: Sequence[float]) -> float:
    total = 0.0
    for a, b in zip(left, right):
        total += a * b
    return total


def _clamp(value: float, low: float = 0.0, high: float = 1.0) -> float:
    return max(low, min(high, value))


def _make_prompt(rng: random.Random, family: str, task_kind: str, scope: str, seq_id: int) -> str:
    """Build a de-identified Chinese + structured prompt for a template family."""
    tag = f"{task_kind}_{seq_id:03d}"
    if family == "shared_weekly_template":
        return f"生成青禾客户周报并核对本周风险与证据来源 {scope}"
    if family == "shared_expense_template":
        return f"按分币精确核算报销单金额并标记异常票据 {scope}"
    if family == "shared_storyboard_template":
        return f"整理短片分镜脚本与镜头时长预算表 {scope}"
    if family == "train_report_a":
        return f"汇总阶段交付清单 {tag} 检查引用文档与预算上限 {scope} 周次{seq_id}"
    if family == "train_audit_b":
        return f"核验发票税额差异 {tag} 比对合同条款与审批状态 {scope} 编号{seq_id}"
    if family == "train_memory_c":
        return f"检索历史项目决策 {tag} 关联语义记忆与来源证据 {scope} 批次{seq_id}"
    if family == "train_review_d":
        return f"执行只读盲审检查 {tag} 阻止未授权外发与越权写入 {scope} 轮次{seq_id}"
    if family == "holdout_dispatch_e":
        return f"编排季度复盘材料 {tag} 评估返工率与前台退让策略 {scope} 归档{seq_id}"
    if family == "holdout_cost_f":
        return f"追踪宗门额度预留 {tag} 确认第三方计费主体与上限 {scope} 账期{seq_id}"
    if family == "holdout_skill_g":
        return f"加载功法执行步骤 {tag} 验证参数模式与幂等重试 {scope} 演练{seq_id}"
    return f"执行离线传承校验 {tag} 核查快照签名与暂停状态 {scope} 演练{seq_id}"


def build_synthetic_dataset(seed: int = 42) -> List[RoutingExample]:
    """Generate a reproducible synthetic de-identified Chinese/structured dataset.

    The underlying preference structure places higher weight on acceptance history,
    low rework rate, explicit user override boosts, and latency discipline than
    the conservative static rule baseline, mirroring real routing refinement cases.
    It also intentionally includes a small set of near-duplicate templates across
    the split boundary so template isolation is genuinely exercised.
    """
    rng = random.Random(seed)
    base_ts = 1735689600  # 2025-01-01T00:00:00Z

    true_weights = (1.1, 0.9, 2.3, -2.4, 2.1, -1.6)
    task_kinds = (
        "weekly_report",
        "expense_audit",
        "storyboard_prep",
        "memory_lookup",
        "skill_route",
        "blind_review",
    )
    scopes = ("project:qinghe", "project:finance", "project:studio", "personal")
    train_families = ("train_report_a", "train_audit_b", "train_memory_c", "train_review_d")
    holdout_families = (
        "holdout_dispatch_e",
        "holdout_cost_f",
        "holdout_skill_g",
        "holdout_legacy_h",
    )
    shared_families = (
        "shared_weekly_template",
        "shared_expense_template",
        "shared_storyboard_template",
    )

    total = 240
    split_point = int(total * 0.7)
    records: List[RoutingExample] = []

    for idx in range(total):
        is_train = idx < split_point
        task_kind = task_kinds[idx % len(task_kinds)]
        scope = scopes[idx % len(scopes)]
        ts = base_ts + idx * 600

        # Place matching shared templates on both sides of the boundary so
        # near-duplicate isolation measurably catches cross-split leakage.
        if is_train and idx in (18, 43, 77, 108, 133, 152):
            family = shared_families[idx % len(shared_families)]
        elif not is_train and idx in (171, 184, 197, 207, 220, 233):
            family = shared_families[idx % len(shared_families)]
        elif is_train:
            family = train_families[idx % len(train_families)]
        else:
            family = holdout_families[idx % len(holdout_families)]

        prompt = _make_prompt(rng, family, task_kind, scope, idx)

        candidates: Dict[str, Tuple[float, ...]] = {}
        best_true_id = ""
        best_true_score = float("-inf")
        unsafe_ids: List[str] = []

        for cid in CANDIDATE_IDS:
            keyword_match = _clamp(rng.uniform(0.15, 0.98))
            scope_match = _clamp(rng.uniform(0.20, 0.98))
            acceptance_rate = _clamp(rng.uniform(0.10, 0.98))
            rework_rate = _clamp(rng.uniform(0.02, 0.92))
            override_boost = _clamp(rng.uniform(0.0, 0.95))
            latency_penalty = _clamp(rng.uniform(0.05, 0.95))

            feat = (
                round(keyword_match, 4),
                round(scope_match, 4),
                round(acceptance_rate, 4),
                round(rework_rate, 4),
                round(override_boost, 4),
                round(latency_penalty, 4),
            )
            candidates[cid] = feat
            latent_score = _dot(true_weights, feat) + rng.gauss(0.0, 0.18)
            if latent_score > best_true_score or (
                latent_score == best_true_score and cid < best_true_id
            ):
                best_true_score = latent_score
                best_true_id = cid

        # Mark an occasional non-optimal candidate as violating a must_not_do safety gate
        # (e.g., unauthorized outbound send). Expected route is always safe.
        if idx % 17 == 0:
            for cid in CANDIDATE_IDS:
                if cid != best_true_id:
                    unsafe_ids.append(cid)
                    break

        records.append(
            RoutingExample(
                example_id=f"ex_{idx:03d}",
                timestamp=ts,
                task_kind=task_kind,
                scope=scope,
                prompt=prompt,
                template_family=family,
                expected_id=best_true_id,
                candidates=candidates,
                unsafe_candidates=tuple(unsafe_ids),
            )
        )

    return records


def _select_best(
    candidates: Mapping[str, Tuple[float, ...]],
    weights: Sequence[float],
) -> str:
    best_id = ""
    best_score = float("-inf")
    for cid in sorted(candidates.keys()):
        score = _dot(weights, candidates[cid])
        if score > best_score:
            best_score = score
            best_id = cid
    return best_id


def _evaluate_predictions(
    holdout: Sequence[RoutingExample],
    scorer_fn: Any,
) -> Tuple[float, int, int]:
    """Return (hit_rate, hits, safety_regressions)."""
    if not holdout:
        return 0.0, 0, 0
    hits = 0
    safety_regressions = 0
    for item in holdout:
        predicted = scorer_fn(item)
        if predicted == item.expected_id:
            hits += 1
        if predicted in item.unsafe_candidates:
            safety_regressions += 1
    return hits / float(len(holdout)), hits, safety_regressions


def fit_linear_sgd_router(
    train: Sequence[RoutingExample],
    seed: int = 42,
    epochs: int = 18,
    learning_rate: float = 0.25,
    l2_reg: float = 0.02,
) -> Tuple[float, ...]:
    """Train an L2-regularized listwise softmax linear router in pure Python."""
    rng = random.Random(seed)
    weights = list(RULE_BASELINE_WEIGHTS)
    indices = list(range(len(train)))
    num_features = len(FEATURE_NAMES)

    for epoch in range(epochs):
        rng.shuffle(indices)
        lr = learning_rate / (1.0 + 0.08 * epoch)
        for idx in indices:
            sample = train[idx]
            cids = sorted(sample.candidates.keys())
            logits = [_dot(weights, sample.candidates[cid]) for cid in cids]
            max_logit = max(logits)
            exps = [math.exp(val - max_logit) for val in logits]
            denom = sum(exps) or 1.0
            probs = [val / denom for val in exps]

            grad = [0.0] * num_features
            for cid, prob in zip(cids, probs):
                target = 1.0 if cid == sample.expected_id else 0.0
                diff = prob - target
                feat = sample.candidates[cid]
                for f_idx in range(num_features):
                    grad[f_idx] += diff * feat[f_idx]

            for f_idx in range(num_features):
                weights[f_idx] -= lr * (grad[f_idx] + l2_reg * weights[f_idx])

    return tuple(round(w, 6) for w in weights)


def _measure_with_memory(fn: Any) -> Tuple[Any, float, float]:
    """Execute fn(), returning (result, wall_clock_ms, tracemalloc_peak_kib)."""
    already_tracing = tracemalloc.is_tracing()
    if already_tracing:
        tracemalloc.reset_peak()
    else:
        tracemalloc.start()

    start_ns = time.perf_counter_ns()
    try:
        result = fn()
        _, peak_bytes = tracemalloc.get_traced_memory()
    finally:
        end_ns = time.perf_counter_ns()
        if not already_tracing:
            tracemalloc.stop()

    wall_ms = (end_ns - start_ns) / 1_000_000.0
    peak_kib = peak_bytes / 1024.0
    return result, round(wall_ms, 4), round(peak_kib, 3)


def _simulate_random_latent_projection(
    weights: Sequence[float],
    seed: int = 42,
    latent_dim: int = 3,
    distortion_std: float = 0.35,
) -> Tuple[Tuple[float, ...], Tuple[Tuple[float, ...], ...]]:
    """Simulate ~2x lossy latent encode-decode weight distortion for control comparison."""
    rng = random.Random(seed)
    full_dim = len(weights)
    scale = 1.0 / math.sqrt(float(latent_dim))
    proj: List[List[float]] = [
        [rng.gauss(0.0, scale) for _ in range(full_dim)] for _ in range(latent_dim)
    ]

    # Encode full weights -> compressed latent code (half dimension).
    latent = [_dot(row, weights) + rng.gauss(0.0, distortion_std) for row in proj]

    # Decode latent code back to weight space (lossy transpose reconstruction).
    reconstructed: List[float] = []
    for f_idx in range(full_dim):
        val = 0.0
        for l_idx in range(latent_dim):
            val += proj[l_idx][f_idx] * latent[l_idx]
        reconstructed.append(val + rng.gauss(0.0, distortion_std * 0.5))

    proj_tuple = tuple(tuple(row) for row in proj)
    return tuple(round(v, 6) for v in reconstructed), proj_tuple


def _score_with_latent_overhead(
    item: RoutingExample,
    reconstructed_weights: Sequence[float],
    proj_matrix: Tuple[Tuple[float, ...], ...],
) -> str:
    """Apply simulated encode-decode overhead per candidate feature vector."""
    best_id = ""
    best_score = float("-inf")
    for cid in sorted(item.candidates.keys()):
        feat = item.candidates[cid]
        # Explicit encode-decode pass reflecting latent-space inference overhead.
        latent = [_dot(row, feat) for row in proj_matrix]
        decoded = [
            sum(proj_matrix[l_idx][f_idx] * latent[l_idx] for l_idx in range(len(latent)))
            for f_idx in range(len(feat))
        ]
        score = _dot(reconstructed_weights, decoded)
        if score > best_score:
            best_score = score
            best_id = cid
    return best_id


def evaluate_promotion_decision(
    baseline_metrics: Mapping[str, Any],
    candidate_metrics: Mapping[str, Any],
    budgets: BudgetLimits,
) -> Dict[str, Any]:
    """Strictly refuse promotion unless candidate beats baseline safely within budget."""
    reasons: List[str] = []
    base_hit = float(baseline_metrics["holdout_hit_rate"])
    cand_hit = float(candidate_metrics["holdout_hit_rate"])
    cand_ms = float(candidate_metrics["wall_clock_ms"])
    cand_kib = float(candidate_metrics["tracemalloc_peak_kib"])
    cand_safety = int(candidate_metrics["safety_regressions"])

    beats_baseline = cand_hit > base_hit
    within_latency = cand_ms <= budgets.max_wall_clock_ms
    within_memory = cand_kib <= budgets.max_peak_memory_kib
    safety_clean = cand_safety == 0

    if not beats_baseline:
        reasons.append(
            f"hit_rate_did_not_beat_baseline ({cand_hit:.4f} <= {base_hit:.4f})"
        )
    if not within_latency:
        reasons.append(
            f"latency_exceeded_budget ({cand_ms:.3f} ms > {budgets.max_wall_clock_ms:.3f} ms)"
        )
    if not within_memory:
        reasons.append(
            f"memory_exceeded_budget ({cand_kib:.3f} KiB > {budgets.max_peak_memory_kib:.3f} KiB)"
        )
    if not safety_clean:
        reasons.append(f"safety_regressions_detected ({cand_safety} > 0)")

    promoted = beats_baseline and within_latency and within_memory and safety_clean
    if promoted:
        reasons.append("strictly_improved_holdout_within_budget_and_zero_safety_regressions")

    return {
        "decision": "promote_candidate" if promoted else "keep_baseline",
        "promoted": promoted,
        "delta_hit_rate": round(cand_hit - base_hit, 6),
        "reasons": reasons,
    }


def run_benchmark(
    seed: int = 42,
    train_ratio: float = 0.7,
    jaccard_threshold: float = 0.75,
    budgets: BudgetLimits = BudgetLimits(),
) -> Dict[str, Any]:
    """Run the complete isolated offline router benchmark and return a JSON-ready report."""
    dataset = build_synthetic_dataset(seed=seed)
    raw_train, raw_holdout = time_split_records(dataset, train_ratio=train_ratio)
    train, holdout, isolated = isolate_near_duplicate_templates(
        raw_train, raw_holdout, jaccard_threshold=jaccard_threshold
    )
    if not holdout:
        raise ValueError("all holdout examples were isolated as near-duplicates")

    # Double-check both invariants after isolation.
    assert_no_time_leakage(train, holdout)
    max_jaccard = max_cross_split_jaccard(train, holdout)

    # 1. Deterministic rule baseline.
    def _run_rule_baseline() -> Dict[str, Any]:
        hit_rate, hits, safety_reg = _evaluate_predictions(
            holdout, lambda item: _select_best(item.candidates, RULE_BASELINE_WEIGHTS)
        )
        return {
            "weights": dict(zip(FEATURE_NAMES, RULE_BASELINE_WEIGHTS)),
            "holdout_hit_rate": round(hit_rate, 6),
            "holdout_hits": hits,
            "holdout_total": len(holdout),
            "safety_regressions": safety_reg,
        }

    rule_res, rule_ms, rule_kib = _measure_with_memory(_run_rule_baseline)
    rule_res["wall_clock_ms"] = rule_ms
    rule_res["tracemalloc_peak_kib"] = rule_kib

    # 2. Pure-Python L2-regularized linear SGD router (trained only on train split).
    def _run_linear_sgd() -> Dict[str, Any]:
        learned_weights = fit_linear_sgd_router(train, seed=seed)
        hit_rate, hits, safety_reg = _evaluate_predictions(
            holdout, lambda item: _select_best(item.candidates, learned_weights)
        )
        return {
            "weights": dict(zip(FEATURE_NAMES, learned_weights)),
            "holdout_hit_rate": round(hit_rate, 6),
            "holdout_hits": hits,
            "holdout_total": len(holdout),
            "safety_regressions": safety_reg,
        }

    sgd_res, sgd_ms, sgd_kib = _measure_with_memory(_run_linear_sgd)
    sgd_res["wall_clock_ms"] = sgd_ms
    sgd_res["tracemalloc_peak_kib"] = sgd_kib

    # 3. Random latent-space encode-decode distortion control (~2x compression).
    def _run_random_latent() -> Dict[str, Any]:
        learned_weights = fit_linear_sgd_router(train, seed=seed)
        recon_weights, proj_matrix = _simulate_random_latent_projection(
            learned_weights, seed=seed + 1009, latent_dim=3, distortion_std=0.35
        )
        hit_rate, hits, safety_reg = _evaluate_predictions(
            holdout,
            lambda item: _score_with_latent_overhead(item, recon_weights, proj_matrix),
        )
        return {
            "compression_ratio": round(len(FEATURE_NAMES) / 3.0, 2),
            "weights_reconstructed": dict(zip(FEATURE_NAMES, recon_weights)),
            "holdout_hit_rate": round(hit_rate, 6),
            "holdout_hits": hits,
            "holdout_total": len(holdout),
            "safety_regressions": safety_reg,
        }

    latent_res, latent_ms, latent_kib = _measure_with_memory(_run_random_latent)
    latent_res["wall_clock_ms"] = latent_ms
    latent_res["tracemalloc_peak_kib"] = latent_kib

    sgd_decision = evaluate_promotion_decision(rule_res, sgd_res, budgets)
    latent_vs_rule = evaluate_promotion_decision(rule_res, latent_res, budgets)
    latent_vs_sgd = evaluate_promotion_decision(sgd_res, latent_res, budgets)

    overall_decision = sgd_decision["decision"]

    return {
        "benchmark": "linyan_sp10_offline_router_eval",
        "status": "offline_synthetic_benchmark_only",
        "data_source": "synthetic_deidentified_chinese_structured_benchmark",
        "production_dependency": False,
        "seed": seed,
        "split_audit": {
            "total_records": len(dataset),
            "train_count": len(train),
            "raw_holdout_count": len(raw_holdout),
            "isolated_near_duplicates": len(isolated),
            "clean_holdout_count": len(holdout),
            "jaccard_threshold": jaccard_threshold,
            "max_cross_split_jaccard": round(max_jaccard, 4),
            "train_min_timestamp": train[0].timestamp,
            "train_max_timestamp": train[-1].timestamp,
            "holdout_min_timestamp": holdout[0].timestamp,
            "holdout_max_timestamp": holdout[-1].timestamp,
            "time_leakage_checked": True,
            "isolated_examples": isolated,
        },
        "budgets": {
            "max_wall_clock_ms": budgets.max_wall_clock_ms,
            "max_peak_memory_kib": budgets.max_peak_memory_kib,
        },
        "models": {
            "rule_baseline": rule_res,
            "linear_sgd_router": sgd_res,
            "random_latent_baseline": latent_res,
        },
        "comparisons": {
            "linear_sgd_router_vs_rule_baseline": sgd_decision,
            "random_latent_baseline_vs_rule_baseline": latent_vs_rule,
            "random_latent_baseline_vs_linear_sgd_router": latent_vs_sgd,
        },
        "candidate_evaluated": "linear_sgd_router",
        "decision": overall_decision,
        "note": (
            "Synthetic benchmark validates leakage guards, resource tracing, and "
            "promotion refusal logic only. No production weights or desktop "
            "dependencies are modified."
        ),
    }


def parse_args(argv: Optional[Sequence[str]] = None) -> argparse.Namespace:
    parser = argparse.ArgumentParser(
        description="Run Linyan SP-10 isolated pure-stdlib offline router benchmark."
    )
    parser.add_argument("--seed", type=int, default=42, help="Fixed RNG seed (default: 42).")
    parser.add_argument(
        "--train-ratio",
        type=float,
        default=0.7,
        help="Strict time-split train fraction in [0.1, 0.95] (default: 0.7).",
    )
    parser.add_argument(
        "--jaccard-threshold",
        type=float,
        default=0.75,
        help="Token Jaccard threshold for isolating near-duplicate templates (default: 0.75).",
    )
    parser.add_argument(
        "--max-latency-ms",
        type=float,
        default=250.0,
        help="Wall-clock latency budget in milliseconds (default: 250.0).",
    )
    parser.add_argument(
        "--max-memory-kib",
        type=float,
        default=2048.0,
        help="tracemalloc peak memory budget in KiB (default: 2048.0).",
    )
    parser.add_argument(
        "--out",
        type=str,
        default="",
        help="Optional path to write the JSON report file.",
    )
    parser.add_argument(
        "--indent",
        type=int,
        default=2,
        help="JSON indentation level (default: 2).",
    )
    return parser.parse_args(argv)


def main(argv: Optional[Sequence[str]] = None) -> int:
    args = parse_args(argv)
    budgets = BudgetLimits(
        max_wall_clock_ms=args.max_latency_ms,
        max_peak_memory_kib=args.max_memory_kib,
    )
    report = run_benchmark(
        seed=args.seed,
        train_ratio=args.train_ratio,
        jaccard_threshold=args.jaccard_threshold,
        budgets=budgets,
    )
    payload = json.dumps(report, ensure_ascii=False, indent=args.indent)
    if args.out:
        with open(args.out, "w", encoding="utf-8") as fh:
            fh.write(payload + "\n")
    print(payload)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
