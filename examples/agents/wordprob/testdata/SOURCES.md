# Sources

`gsm8k.jsonl` holds the first 50 problems of GSM8K's test set, from
<https://github.com/openai/grade-school-math>, `grade_school_math/data/test.jsonl`
(SHA-256 `3730d312f6e3440559ace48831e51066acaca737f6eabec99bccb9e4b3c39d14`),
fetched on 2026-11-30. Each line keeps the problem, its worked solution, and the
number after `####` as `answer`, with commas removed.

`gsm8k-train.jsonl` holds the first 1,000 problems of GSM8K's train split,
`grade_school_math/data/train.jsonl` from the same repository (SHA-256
`17f347dc51477c50d4efb83959dbb7c56297aba886e5544ee2aaed3024813465`), fetched
on 2026-12-02. The worked-examples step (#391) shows the nearest of them before
each problem. Each line keeps the problem, its worked solution with the
`<<16-3-4=9>>` calculator notes taken out, and the number after `####` as
`answer`, with commas removed. The id is the line's place in the train split.

GSM8K is © 2021 OpenAI, under the MIT License:

> Permission is hereby granted, free of charge, to any person obtaining a copy of
> this software and associated documentation files (the "Software"), to deal in
> the Software without restriction, including without limitation the rights to
> use, copy, modify, merge, publish, distribute, sublicense, and/or sell copies of
> the Software, and to permit persons to whom the Software is furnished to do so,
> subject to the following conditions:
>
> The above copyright notice and this permission notice shall be included in all
> copies or substantial portions of the Software.
>
> THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
> IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS
> FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR
> COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN
> AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION
> WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.

`math.jsonl` holds 50 problems from the MATH test set (Hendrycks et al. 2021),
from the Hugging Face dataset `EleutherAI/hendrycks_math` at revision
`21a5633873b6a120296cce3e2df9d5550074f4a3`, fetched on 2026-11-30. They are
the problems at levels 3 to 5 whose `\boxed{}` answer is a plain integer,
taken in test-set order and in turn from each of the seven subjects. Each line
keeps the problem, the integer answer, the level and the subject. MATH is
under the MIT License, © 2021 Dan Hendrycks and the dataset's other authors.
