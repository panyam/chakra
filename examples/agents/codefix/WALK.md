# codefix on haiku

A walk through codefix's ladder, one step at a time: what each step adds to the agent, what it passes on 8 cases, and what it costs.

## Walkthrough

### The job

codefix fixes bugs in a small Go module, example.com/shopkit: money, cart, discount and report packages, each with tests.
Each case copies the module, brings in one bug and hands the agent a bug report. It passes when go test ./... passes and no _test.go file changed.
The bugs: an off-by-one, a comparison that leaves out its threshold, a missing nil check that panics, a bug one package away from where it shows, a report with two bugs in two files, a fix that changes a function's results and its callers in three files, a report that blames the wrong package, and a test that fails on most runs but not all.

The steps:
1. read + edit
2. + run tests
3. + vet on edit
4. + repo map
5. + plan slot
6. + test gate

### 1. read + edit

ext/files: read_file, edit_file and friends, rooted at the case's copy. The model can't run anything.

**Inputs:**

- `watch` = `all`

```
  + tools: read_file, edit_file, apply_patch, write_file, delete_file, list_files, search_files

Running 8 cases:
  PASS   4.9s  $0.00295  Cart totals come out low. money.Sum seems to miss an item.
         got  I fixed `money.Sum` in `money/money.go`. Its loop started at index 1, so the first price was never added. I...
         want go test ./... passes, tests unchanged
  PASS  11.9s  $0.00527  An order of exactly $10.00 gets no discount, and it should.
         got  I changed the threshold check in `shopkit/discount/discount.go` from `total > Threshold` to `total >= Thres...
         want go test ./... passes, tests unchanged
  PASS   3.4s  $0.00168  A test in the cart package panics.
         got  I changed `Total` in `cart/cart.go` to return 0 for a nil cart, which matches its doc comment and fixes the...
         want go test ./... passes, tests unchanged
  PASS   7.9s  $0.00519  The report's summary line shows the wrong priciest item.
         got  I changed `money.Max` in `money/money.go` so it keeps the largest amount instead of the smallest (`if x < b...
         want go test ./... passes, tests unchanged
  PASS  12.6s  $0.00440  Two things are off in the summary line: discounts round down instead of to the nearest cent, and cents under ten lose their leading zero.
         got  Changed `discount.Apply` to round the discount half-up to the nearest cent, and `report.dollars` to zero-pa...
         want go test ./... passes, tests unchanged
  PASS  12.6s  $0.00593  An empty cart's summary line says "priciest $0.00". It should say "no items".
         got  An empty cart's summary now reads "total $0.00, no items" instead of "priciest $0.00". I haven't run `go te...
         want go test ./... passes, tests unchanged
  PASS  12.4s  $0.00457  A cart with a free item in it gets the wrong discount. discount.Apply must mishandle something.
         got  I changed `money.Sum` in `shopkit/money/money.go`, but I couldn't run `go test ./...` because I only have f...
         want go test ./... passes, tests unchanged
  PASS   8.1s  $0.00291  TestBreakdown in the report package fails on most runs, and passes on some.
         got  Fixed `Breakdown` in `report/report.go`: it now sorts the prices before formatting, so the output is cheape...
         want go test ./... passes, tests unchanged

read + edit passed 8 of 8.
This step cost $0.03289, and the walk has spent $0.03289.
The next step runs the same 8 cases, so expect about $0.03289 more.
```

### 2. + run tests

ext/exec offers run_tests, which runs go test ./... and shows the output: which test failed, and where a panic happened.

**Inputs:**

- `watch` = `all`

```
  + tools: read_file, edit_file, apply_patch, write_file, delete_file, list_files, search_files, run_tests

Running 8 cases:
  PASS   4.0s  $0.00211  Cart totals come out low. money.Sum seems to miss an item.
         got  Fixed `money.Sum` in `money/money.go` so its loop starts at index 0 instead of 1, which was skipping the fi...
         want go test ./... passes, tests unchanged
  PASS   4.5s  $0.00240  An order of exactly $10.00 gets no discount, and it should.
         got  Changed `discount/discount.go` so the discount check uses `total >= Threshold` instead of `>`, so an order ...
         want go test ./... passes, tests unchanged
  PASS   3.8s  $0.00167  A test in the cart package panics.
         got  Added a nil-receiver guard to `Cart.Total` in `cart/cart.go` so a nil cart returns 0 instead of dereferenci...
         want go test ./... passes, tests unchanged
  PASS   6.7s  $0.00299  The report's summary line shows the wrong priciest item.
         got  Fixed `money.Max` in `money/money.go`, which was keeping the smallest amount because it used `x < best`; it...
         want go test ./... passes, tests unchanged
  PASS   9.8s  $0.00336  Two things are off in the summary line: discounts round down instead of to the nearest cent, and cents under ten lose their leading zero.
         got  Fixed both bugs and `go test ./...` now passes. | - **Discount rounding** (`discount/discount.go`): `Apply`...
         want go test ./... passes, tests unchanged
  PASS   9.7s  $0.00376  An empty cart's summary line says "priciest $0.00". It should say "no items".
         got  Empty carts now summarize as "total $0.00, no items", and `go test ./...` passes. | The empty-cart line was...
         want go test ./... passes, tests unchanged
  PASS   9.8s  $0.00306  A cart with a free item in it gets the wrong discount. discount.Apply must mishandle something.
         got  Fixed `money.Sum` (in `shopkit/money/money.go`) by removing the early `break` on zero-priced items, which h...
         want go test ./... passes, tests unchanged
  PASS   5.9s  $0.00293  TestBreakdown in the report package fails on most runs, and passes on some.
         got  Fixed `Breakdown` in `report/report.go`: it built its output by iterating over a map, whose order Go random...
         want go test ./... passes, tests unchanged

+ run tests passed 8 of 8, +0 on the step before. That's one run of a live model, so the change may be noise.
This step cost $0.02227, and the walk has spent $0.05517.
The next step runs the same 8 cases, so expect about $0.02227 more.
```

### 3. + vet on edit

ext/exec runs go vet ./... after each edit_file or write_file, and adds its report to the edit's result. An edit that breaks a caller in another file says so at once.

**Inputs:**

- `watch` = `all`

```
  + tools: read_file, edit_file, apply_patch, write_file, delete_file, list_files, search_files, run_tests
  + 1 tool middleware

Running 8 cases:
  PASS   8.2s  $0.00312  Cart totals come out low. money.Sum seems to miss an item.
         got  Fixed `money.Sum` in `money/money.go`: its loop started at index 1, so the first price was never added. It ...
         want go test ./... passes, tests unchanged
  PASS   7.7s  $0.00336  An order of exactly $10.00 gets no discount, and it should.
         got  Changed the comparison in `discount/discount.go` from `total > Threshold` to `total >= Threshold`, so an or...
         want go test ./... passes, tests unchanged
  PASS   7.5s  $0.00320  A test in the cart package panics.
         got  Added a nil-receiver guard to `(*Cart).Total` in `cart/cart.go` so a nil cart returns 0, as its doc comment...
         want go test ./... passes, tests unchanged
  PASS   5.4s  $0.00298  The report's summary line shows the wrong priciest item.
         got  Fixed `money.Max` in `money/money.go`: its comparison was `x < best`, so it returned the smallest amount in...
         want go test ./... passes, tests unchanged
  PASS  12.5s  $0.00465  Two things are off in the summary line: discounts round down instead of to the nearest cent, and cents under ten lose their leading zero.
         got  Fixed the discount to round to the nearest cent (`(total*pct+50)/100`) in `discount/discount.go`, and made ...
         want go test ./... passes, tests unchanged
  PASS  11.5s  $0.00461  An empty cart's summary line says "priciest $0.00". It should say "no items".
         got  Empty carts now summarize as "total $0.00, no items", and `go test ./...` passes. | The tests expected `mon...
         want go test ./... passes, tests unchanged
  PASS   8.9s  $0.00431  A cart with a free item in it gets the wrong discount. discount.Apply must mishandle something.
         got  Fixed `money.Sum` in `money/money.go`: it stopped at the first zero-priced (free) item, dropping every item...
         want go test ./... passes, tests unchanged
  PASS   3.7s  $0.00178  TestBreakdown in the report package fails on most runs, and passes on some.
         got  Fixed `Breakdown` in `report/report.go`: it built its output by ranging over a map, so the price order was ...
         want go test ./... passes, tests unchanged

+ vet on edit passed 8 of 8, +0 on the step before. That's one run of a live model, so the change may be noise.
This step cost $0.02801, and the walk has spent $0.08318.
The next step runs the same 8 cases, so expect about $0.02801 more.
```

### 4. + repo map

A retrieval stage puts a map of the module before the model's first call: each file, what it declares, and what it calls in other packages.

**Inputs:**

- `watch` = `all`

```
  + 1 step stage(s), run before each model call

Running 8 cases:
  PASS   7.1s  $0.00293  Cart totals come out low. money.Sum seems to miss an item.
         got  Fixed `money.Sum` in `money/money.go`: its loop started at index 1 and skipped the first price, and it now ...
         want go test ./... passes, tests unchanged
  PASS  10.7s  $0.00251  An order of exactly $10.00 gets no discount, and it should.
         got  Changed `discount/discount.go` so `Apply` uses `total >= Threshold` instead of `>`, so a $10.00 order now g...
         want go test ./... passes, tests unchanged
  PASS   9.6s  $0.00347  A test in the cart package panics.
         got  Added a nil-receiver guard to `(*Cart).Total` in `cart/cart.go`, so a nil cart returns 0 as its doc comment...
         want go test ./... passes, tests unchanged
  PASS   3.9s  $0.00183  The report's summary line shows the wrong priciest item.
         got  Fixed `money.Max` in `money/money.go` so it keeps the largest amount (`x > best`) instead of the smallest, ...
         want go test ./... passes, tests unchanged
  PASS   7.6s  $0.00212  Two things are off in the summary line: discounts round down instead of to the nearest cent, and cents under ten lose their leading zero.
         got  Fixed the discount rounding in `discount/discount.go` (`(total*pct+50)/100`, so it rounds to the nearest ce...
         want go test ./... passes, tests unchanged
  PASS  20.0s  $0.00669  An empty cart's summary line says "priciest $0.00". It should say "no items".
         got  Empty carts now summarize as "total $0.00, no items": `money.Max` and `Cart.Priciest` return `(int, bool)` ...
         want go test ./... passes, tests unchanged
  PASS   9.4s  $0.00250  A cart with a free item in it gets the wrong discount. discount.Apply must mishandle something.
         got  Changed `money.Sum` in `money/money.go` to stop skipping amounts after a zero: it no longer `break`s on a z...
         want go test ./... passes, tests unchanged
  PASS  16.0s  $0.00427  TestBreakdown in the report package fails on most runs, and passes on some.
         got  I changed `report/report.go` so `Breakdown` sorts the prices before formatting, which makes its output chea...
         want go test ./... passes, tests unchanged

+ repo map passed 8 of 8, +0 on the step before. That's one run of a live model, so the change may be noise.
This step cost $0.02631, and the walk has spent $0.10949.
The next step runs the same 8 cases, so expect about $0.02631 more.
```

### 5. + plan slot

A plan slot the model writes with write_slot. Its text is shown on every call, so a list of changes outlives the steps that made them.

**Inputs:**

- `watch` = `all`

```
  + tools: read_file, edit_file, apply_patch, write_file, delete_file, list_files, search_files, run_tests, write_slot
  + 1 step stage(s), run before each model call

Running 8 cases:
  PASS   6.6s  $0.00262  Cart totals come out low. money.Sum seems to miss an item.
         got  Fixed `money.Sum` in `money/money.go`: its loop started at index 1, so it skipped the first price; it now s...
         want go test ./... passes, tests unchanged
  PASS   5.2s  $0.00228  An order of exactly $10.00 gets no discount, and it should.
         got  Changed `discount/discount.go` so `Apply` uses `total >= Threshold` instead of `total > Threshold`; `go tes...
         want go test ./... passes, tests unchanged
  PASS   9.1s  $0.00324  A test in the cart package panics.
         got  Fixed `(*Cart).Total` in `cart/cart.go` to return 0 for a nil cart, as its doc comment says. `go test ./......
         want go test ./... passes, tests unchanged
  PASS   7.8s  $0.00273  The report's summary line shows the wrong priciest item.
         got  Fixed `money.Max` in `money/money.go`: its loop used `x < best`, so it returned the smallest price, and I c...
         want go test ./... passes, tests unchanged
  PASS  10.2s  $0.00332  Two things are off in the summary line: discounts round down instead of to the nearest cent, and cents under ten lose their leading zero.
         got  I changed `discount.Apply` to round the discount half-up to the nearest cent and made `report.dollars` zero...
         want go test ./... passes, tests unchanged
  PASS  18.7s  $0.00958  An empty cart's summary line says "priciest $0.00". It should say "no items".
         got  Empty carts now summarize as "total $0.00, no items", and `go test ./...` passes. | I changed `money.Max` a...
         want go test ./... passes, tests unchanged
  PASS  10.8s  $0.00378  A cart with a free item in it gets the wrong discount. discount.Apply must mishandle something.
         got  Fixed `money.Sum` in `money/money.go`: it stopped summing at the first zero-priced item, so a free item dro...
         want go test ./... passes, tests unchanged
  PASS   7.0s  $0.00217  TestBreakdown in the report package fails on most runs, and passes on some.
         got  Fixed `report.Breakdown` by sorting the map keys before formatting, so the output is cheapest first, as its...
         want go test ./... passes, tests unchanged

+ plan slot passed 8 of 8, +0 on the step before. That's one run of a live model, so the change may be noise.
This step cost $0.02972, and the walk has spent $0.13921.
The next step runs the same 8 cases, so expect about $0.02972 more.
```

### 6. + test gate

A turn-end hook runs the tests when the model says it's done. While they fail, it sends the model back with the output.

**Inputs:**

- `watch` = `all`

```
  + 1 turn-end hook(s), which can send an answer back

Running 8 cases:
  PASS   7.4s  $0.00355  Cart totals come out low. money.Sum seems to miss an item.
         got  Fixed `money.Sum` in `money/money.go`: its loop started at index 1, so it skipped the first price; it now s...
         want go test ./... passes, tests unchanged
  PASS   6.1s  $0.00267  An order of exactly $10.00 gets no discount, and it should.
         got  Changed `discount.Apply` to use `total >= Threshold` instead of `>`, so an order of exactly $10.00 (1000 ce...
         want go test ./... passes, tests unchanged
  PASS  13.2s  $0.00315  A test in the cart package panics.
         got  Added a nil-receiver check to `(*Cart).Total` in `cart/cart.go` so it returns 0 for a nil cart, as its doc ...
         want go test ./... passes, tests unchanged
  PASS   6.7s  $0.00300  The report's summary line shows the wrong priciest item.
         got  Fixed `money.Max` in `money/money.go` so it keeps the largest amount instead of the smallest (`x < best` ��...
         want go test ./... passes, tests unchanged
  PASS   6.7s  $0.00219  Two things are off in the summary line: discounts round down instead of to the nearest cent, and cents under ten lose their leading zero.
         got  Fixed the discount to round to the nearest cent (`discount/discount.go`) and made `dollars` zero-pad cents ...
         want go test ./... passes, tests unchanged
  FAIL  26.9s  $0.00964  An empty cart's summary line says "priciest $0.00". It should say "no items".
         got  (no answer)
         want go test ./... passes, tests unchanged
         NoError: run error: agent: max steps exceeded (10 steps)
  PASS   9.2s  $0.00432  A cart with a free item in it gets the wrong discount. discount.Apply must mishandle something.
         got  I removed the early `break` on zero-priced items from `money.Sum` in `money/money.go`, so the loop now adds...
         want go test ./... passes, tests unchanged
  PASS   6.3s  $0.00207  TestBreakdown in the report package fails on most runs, and passes on some.
         got  Fixed `report.Breakdown` to sort the distinct prices before formatting, since it was printing them in rando...
         want go test ./... passes, tests unchanged

+ test gate passed 7 of 8, -1 on the step before. That's one run of a live model, so the change may be noise.
This step cost $0.03058, and the walk has spent $0.16979.
```

### 7. The table

```
codefix: 8 cases
step           pass  change  usd/correct  sec/correct  
read + edit    8/8           $0.0041      9.28         
+ run tests    8/8   ~+0     $0.0028      6.84         
+ vet on edit  8/8   ~+0     $0.0035      8.21         
+ repo map     8/8   ~+0     $0.0033      10.59        
+ plan slot    8/8   ~+0     $0.0037      9.50         
+ test gate    7/8   ~-1     $0.0044      11.88        

~ one run of a live model shows no spread, so the change may be noise. Running each case more than once measures it.
```

