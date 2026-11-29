# Sources

`questions.json` holds 20 instances from LongMemEval's `longmemeval_s_cleaned.json`
(https://huggingface.co/datasets/xiaowu0162/longmemeval-cleaned), in the
released schema.

Each instance keeps its question, answer, question date and evidence sessions.
Its haystack is cut from about 50 sessions to 8 to 14: the evidence sessions,
and other sessions of its own haystack, spaced evenly through it, until the
history holds about 24,000 tokens. The sessions keep their dates and their
order. Only `role` and `content` are kept on each turn. A session that
holds a string shaped like a credential is never picked: one ShareGPT
session in gpt4_7a0daae1's haystack holds a GitHub token.

The question ids are e47becba, 51a45a95, 58bf7951, c5e8278d, eeda8a6d,
2318644b, d3ab962e, 2311e44b, cc06de0d, 852ce960, ce6d2d27, 9ea5eabc, 89941a93,
gpt4_4929293a, gpt4_ec93e27f, af082822, gpt4_7a0daae1, 0862e8bf_abs,
19b5f2b3_abs and 2311e44b_abs.

LongMemEval: Benchmarking Chat Assistants on Long-Term Interactive Memory, by
Di Wu, Hongwei Wang, Wenhao Yu, Yuwei Zhang, Kai-Wei Chang and Dong Yu
(https://github.com/xiaowu0162/LongMemEval). The data is under the MIT
License, Copyright (c) 2024 Di Wu:

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
