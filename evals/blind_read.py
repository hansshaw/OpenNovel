"""Build counterbalanced reading packets from Go eval reports and score returned ballots."""
import argparse
from collections import Counter
import hashlib
import json
from pathlib import Path
import random
import tempfile


DIMENSIONS = ("overall", "readability", "voice", "payoff")
ARMS = ("baseline", "variant")


def read(path):
    return json.loads(Path(path).read_text(encoding="utf-8"))


def write(path, value):
    path.write_text(json.dumps(value, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")


def collect_runs(report_path, expected_mode, single_arm=None):
    report = read(report_path)
    if report["mode"] != expected_mode:
        raise ValueError(f"{report_path} mode must be {expected_mode!r}")
    runs = {}
    for case in report["cases"]:
        for run in case["runs"]:
            arm = single_arm or run["arm"]
            if arm not in ARMS:
                raise ValueError(f"Unknown arm {arm!r}")
            key = (case["case_id"], run["repeat"], arm)
            if key in runs:
                raise ValueError(f"Duplicate run {key}")
            result = run["result"]
            if result["outcome"] not in ("PASS", "WARN"):
                raise ValueError(f"{key} has outcome {result['outcome']}; score the failed workflow before comparing prose")
            folder = Path(result["dir"])
            if "artifacts" in folder.parts:
                # Prefer artifacts beside the report, including relocated or archived runs.
                # Use the last occurrence if the output parent is itself named artifacts.
                start = len(folder.parts) - folder.parts[::-1].index("artifacts") - 1
                local = report_path.parent.joinpath(*folder.parts[start:])
                if local.is_dir():
                    folder = local
            files = sorted((p for p in (folder / "chapters").glob("*.md") if p.stem.isdigit()),
                           key=lambda p: int(p.stem))
            chapters = {}
            for p in files:
                chapter = int(p.stem)
                if chapter in chapters:
                    raise ValueError(f"{key} has duplicate chapter {chapter}")
                content = p.read_bytes().decode("utf-8")
                if not content.strip():
                    raise ValueError(f"{key} has empty chapter {chapter}")
                chapters[chapter] = content
            metrics = result["metrics"]
            if not chapters or list(chapters) != list(range(1, metrics["completed_chapters"] + 1)):
                raise ValueError(f"{key} chapter files disagree with the report")
            usage = metrics["usage"]
            known = usage.get("usage_recorded") and not usage.get("missing_usage")
            runs[key] = {"chapters": chapters, "tokens": (
                usage.get("input", 0) + usage.get("output", 0) if known else None)}
    return runs


def prepare(args):
    if args.out.exists():
        raise ValueError("Reading-packet output must be a new directory")
    fixed = read(args.report).get("shared_prefix_chapters", 0)
    if args.compare and fixed != read(args.compare).get("shared_prefix_chapters", 0):
        raise ValueError("Reports have differing shared prefix lengths")
    if args.prefix_chapters is None:
        args.prefix_chapters = fixed
    if args.prefix_chapters < fixed:
        raise ValueError("Must verify every chapter of a shared prefix")
    if args.compare:
        runs = collect_runs(args.report, "single", "baseline")
        runs.update(collect_runs(args.compare, "single", "variant"))
    else:
        runs = collect_runs(args.report, "ab")
    rng = random.Random(args.seed)
    pairs = sorted({key[:2] for key in runs})
    if not pairs:
        raise ValueError("Report has no pairs")
    rng.shuffle(pairs)
    first_left = rng.randrange(2)
    private = {"seed": args.seed, "identical_prefix_chapters": args.prefix_chapters, "usage_excludes_chapters": fixed, "pairs": {}}
    ballots = {group: [] for group in ("I", "II")}
    # Stage on the same filesystem and publish a complete packet at the end.
    args.out.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=args.out.parent) as tmp:
        stage = Path(tmp) / "packets"
        stage.mkdir()
        for group in ballots:
            (stage / group).mkdir()
        for i, (case, repeat) in enumerate(pairs):
            number = f"{i+1:03}"
            books = {arm: runs[(case, repeat, arm)] for arm in ARMS}
            if books["baseline"]["chapters"].keys() != books["variant"]["chapters"].keys():
                raise ValueError(f"{case} repeat {repeat} has different chapter sets")
            chapters = books["baseline"]["chapters"]
            if not 0 <= args.prefix_chapters < len(chapters):
                raise ValueError("Frozen prefix must leave at least one chapter for comparison")
            for ch in range(1, args.prefix_chapters+1):
                if chapters[ch] != books["variant"]["chapters"][ch]:
                    raise ValueError(f"{case} repeat {repeat} 第{ch}章前文不一致")
            left = ARMS[(first_left+i) % 2]
            private["pairs"][number] = {"case": case, "repeat": repeat, "left_I": left, "books": books}
            for group in ballots:
                order = ARMS if (left == "baseline") == (group == "I") else ARMS[::-1]
                for side, arm in zip(("left", "right"), order):
                    chapters = books[arm]["chapters"]
                    body = "\n\n".join(f"## 第{ch}章\n\n{text}" for ch, text in chapters.items())
                    (stage / group / f"{number}-{side}.md").write_text(body, encoding="utf-8")
                ballots[group].append(dict(pair=number, **dict.fromkeys(DIMENSIONS),
                                           conflicts={"left": None, "right": None}))
        key = hashlib.sha256(json.dumps(private, ensure_ascii=False, sort_keys=True).encode()).hexdigest()
        private["packet"] = key
        write(stage / "organizer.json", private)
        for group, rows in ballots.items():
            write(stage / group / "ballot.json", {"packet": key, "group": group, "reader": "", "pairs": rows})
        stage.rename(args.out)
    print(f"{len(pairs)} 对书稿，分发 I 或 II 目录给不同读者。映射和封存原文在 organizer.json。")


def check_conflict(books, conflict):
    if len(conflict) != 2:
        raise ValueError("跨章矛盾须给出两处原文")
    chapters = []
    for source in conflict:
        ch, quote = source["chapter"], source["quote"]
        if type(ch) is not int or not isinstance(quote, str) or not quote.strip():
            raise ValueError("原文须有有效章号与非空逐字引文")
        text = books.get(str(ch), "")
        start = text.find(quote)
        if start < 0 or text.find(quote, start+1) >= 0:
            raise ValueError(f"第{ch}章引文未匹配或不唯一：{quote!r}")
        chapters.append(ch)
    if chapters[0] == chapters[1]:
        raise ValueError("两处引文必须分属不同章节")
    return tuple(sorted((s["chapter"], s["quote"]) for s in conflict))


def score(args):
    private = read(args.key)
    counts = {d: Counter() for d in DIMENSIONS}
    conflicts = Counter()
    characters = Counter()
    seen = set()
    for path in args.ballots:
        ballot = read(path)
        reader = ballot["reader"].strip()
        if not reader or reader in seen or ballot["packet"] != private["packet"] or ballot["group"] not in ("I","II"):
            raise ValueError(f"{path} 中的读者 ID、组别或批次无效")
        seen.add(reader)
        pairs = ballot["pairs"]
        if len(pairs) != len(private["pairs"]) or {r["pair"] for r in pairs} != private["pairs"].keys():
            raise ValueError(f"{path} 有重复或漏填的书稿对")
        for row in pairs:
            entry = private["pairs"][row["pair"]]
            order = ARMS if (entry["left_I"] == "baseline") == (ballot["group"] == "I") else ARMS[::-1]
            arms = dict(zip(("left", "right"), order))
            for d in DIMENSIONS:
                vote = row[d]
                if vote not in ("left", "right", "tie"):
                    raise ValueError(f"{path} {row['pair']} {d} 未投有效票")
                counts[d][arms.get(vote, "tie")] += 1
            for side, arm in arms.items():
                reported = row["conflicts"][side]
                if not isinstance(reported, list):
                    raise ValueError("判断无跨章矛盾时请显式填写 []")
                story = entry["books"][arm]["chapters"]
                verified = {check_conflict(story, item) for item in reported}
                if len(verified) != len(reported):
                    raise ValueError("同一对引文在本张读稿表中重复")
                conflicts[arm] += len(verified)
                characters[arm] += sum(len(text) for text in story.values())
    output = {"readers": len(seen), "pairs": len(private["pairs"]),
              "votes": {d: {k: counts[d][k] for k in (*ARMS, "tie")} for d in DIMENSIONS}}
    for arm in ARMS:
        books = [entry["books"][arm] for entry in private["pairs"].values()]
        tokens = [b["tokens"] for b in books]
        output[arm] = {"reader_confirmed_conflicts": conflicts[arm], "characters_read": characters[arm],
                       "conflicts_per_10000_characters": round(10000*conflicts[arm]/characters[arm], 3),
                       "input_plus_output_tokens_per_chapter": (round(sum(tokens)/sum(len(b["chapters"])-private["usage_excludes_chapters"] for b in books), 1)
                                                                if all(t is not None for t in tokens) else None)}
    print(json.dumps(output, indent=2, ensure_ascii=False))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(required=True)
    prep = commands.add_parser("prepare")
    prep.add_argument("--report", type=Path, required=True)
    prep.add_argument("--compare", type=Path, help="second single-mode report when using existing baseline outputs")
    prep.add_argument("--prefix-chapters", type=int, help="require the first N chapters of each pair to match byte for byte")
    prep.add_argument("--out", type=Path, required=True)
    prep.add_argument("--seed", type=int, required=True)
    prep.set_defaults(action=prepare)
    tally = commands.add_parser("score")
    tally.add_argument("--key", type=Path, required=True)
    tally.add_argument("ballots", type=Path, nargs="+")
    tally.set_defaults(action=score)
    opts = parser.parse_args()
    try:
        opts.action(opts)
    except (OSError, ValueError, KeyError, TypeError) as exc:
        parser.exit(1, f"评测未完成：{exc}\n")
