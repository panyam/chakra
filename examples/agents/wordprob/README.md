# wordprob

50 grade-school word problems from GSM8K, each with one numeric answer that
code checks exactly. It's the first task of the thinking mission (#395), and
its ladder has one step for now: the bare model. #386 adds the steps after it.

Before anything gets built on a task, the mission measures whether search can
help on it at all (#385). A model asked the same question 16 times, with
sampling on, gets some questions right every time, some never, and some only
now and then. pass@1 is the share it gets right in one try. pass@16 is the
share it gets right in at least one of 16. A wide gap says the right answer
is among the model's samples, so voting, checks or search can find it. A
narrow gap says the model needs a tool or more knowledge instead.

```
make calibrate K=16 LIVE=qwen3-1.7b,qwen3-4b,qwen3-8b,qwen3-14b
```

`make calibrate` runs a step K times per case on each connection, and prints
pass@1, pass@4 and pass@16. It estimates each from all 16 runs, with the
unbiased estimator from the Codex paper (`eval.PassAtK`). The connections
are llama.cpp servers, one per model, set up below.

## The eval

The first 50 problems of GSM8K's test set, in `testdata/gsm8k.jsonl` (MIT
licence, see `testdata/SOURCES.md`). The model ends with `Answer: <number>`.
The scorer reads the last number on the last such line, or the last number
in the answer when there's no such line, and passes it when it equals the
problem's answer.

On the scripted model, which answers the even-numbered problems right and the
odd ones one too high, the bare step passes 25 of 50.

## Running local models

Each Qwen3 size runs on its own `llama-server`, with thinking off through the
chat template (`reasoningEffort: "none"` on a `llamacpp` connection sends
`enable_thinking: false`) and Qwen3's sampling for non-thinking use:

```
llama-server -m Qwen3-4B-Q4_K_M.gguf --port 8092 -c 32768 -np 4 --jinja \
  --temp 0.7 --top-p 0.8 --top-k 20 --min-p 0 -ngl 99
```

and a connection in the profile:

```json
"qwen3-4b": {"type": "llamacpp", "baseUrl": "http://127.0.0.1:8092/v1",
             "model": "qwen3-4b", "reasoningEffort": "none", "maxTokens": 1024}
```
