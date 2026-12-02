"""Regenerate frozen cl100k_base counts (optional, requires tiktoken==0.12.0)."""
import hashlib
from importlib.metadata import version
import json
from pathlib import Path

import tiktoken

if version('tiktoken') != '0.12.0':
    raise SystemExit('Install tiktoken==0.12.0 to regenerate this reference.')

fixture = Path(__file__).resolve().parent / 'fixtures' / 'harbor-recall'
questions = json.loads((fixture / 'questions.json').read_text(encoding='utf-8'))
chapters = json.loads((fixture / 'book.json').read_text(encoding='utf-8'))['chapters']
headers = [q['text'] + '\n' + ' '.join(q.get('payoffs', [])) + '\n' for q in questions]
passages = [f"第{n}章\n{c['text']}\n" for n, c in enumerate(chapters, 1)]
encoding = tiktoken.get_encoding('cl100k_base')
encoded = {s: encoding.encode_ordinary(s) for s in headers + passages}
# Each boundary has a trailing newline followed by 第. Verify literal BPE IDs
# are concatenable at every possible boundary before freezing their lengths.
for first in encoded:
    for second in passages:
        if encoding.encode_ordinary(first + second) != encoded[first] + encoded[second]:
            raise SystemExit('Input boundary changes tokenizer output; update the packet representation.')
reference = {hashlib.sha256(s.encode()).hexdigest(): len(v) for s, v in encoded.items()}
(fixture / 'cl100k_counts.json').write_text(json.dumps(reference, sort_keys=True, indent=2)+'\n', encoding='utf-8')
