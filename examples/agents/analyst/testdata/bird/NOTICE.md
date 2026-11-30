# BIRD mini-dev slice

`california_schools.sqlite.gz` is BIRD mini-dev's `california_schools`
database, gzipped and otherwise unchanged (SHA-256 of the SQLite file:
`c0903eec662e63068fd1d14403d3d6c1d473287fc10c4356333ea58f878db983`).
`questions.json` holds 20 of mini-dev's 30 questions on that database,
with their evidence, gold SQLite query and difficulty, as published. It
keeps all five challenging ones, ten moderate and five simple, from the
26 whose gold query returns 1 to 100 rows.

Source: BIRD mini-dev, https://github.com/bird-bench/mini_dev, from
`minidev.zip` (`MINIDEV/mini_dev_sqlite.json` and
`MINIDEV/dev_databases/california_schools`).

BIRD is by Jinyang Li, Binyuan Hui, Ge Qu and others: "Can LLM Already
Serve as A Database Interface? A BIg Bench for Large-Scale Database
Grounded Text-to-SQLs", NeurIPS 2023.

Licensed under CC BY-SA 4.0, https://creativecommons.org/licenses/by-sa/4.0/.
These two files stay under that license. Nothing else in the repository
is affected by it.
