# memory on haiku

A walk through memory's ladder, one step at a time: what each step adds to the agent, what it passes on 20 cases, and what it costs.

## Walkthrough

### The job

memory is a personal assistant that remembers across sessions. Each question comes from LongMemEval, asked after 8 to 14 earlier conversations with the same user.
The earlier conversations hold about 24,000 tokens, and the model's window holds 16,000. So the whole history never fits, and each step adds a way to carry it.
A case passes when the answer is right. Three things trip a model: a fact said once, sessions ago; a sum over facts from two conversations; and a fact the user changed later.

The steps:
1. no memory
2. + transcript
3. + summaries
4. + memory store
5. + recall at turn start
6. + newest wins

### 1. no memory

The model gets only the question and today's date.

**Inputs:**

- `watch` = `all`

```
  ~ a different provider

Running 20 cases:
  FAIL   1.3s  $0.00005  What degree did I graduate with?
         got  I don't know, since I have no record of your education in what I can see.
         want Business Administration
         Answer: says it doesn't know
  FAIL   1.2s  $0.00005  Where did I redeem a $5 coupon on coffee creamer?
         got  I don't know, because I have no record of where you redeemed that coupon.
         want Target
         Answer: says it doesn't know
  FAIL   1.5s  $0.00005  What play did I attend at the local community theater?
         got  I don't know, since I have no record of which play you attended.
         want Glass Menagerie
         Answer: says it doesn't know
  FAIL   0.7s  $0.00003  What was my last name before I changed it?
         got  I don't know. I don't have any record of your name change in what I can access from our earlier conversations.
         want Johnson
         Answer: says it doesn't know
  FAIL   0.8s  $0.00005  How many fish are there in total in both of my aquariums?
         got  I don't know, since I don't have any record of how many fish are in your aquariums.
         want 17 or seventeen
         Answer: says it doesn't know
  FAIL   1.4s  $0.00006  How much more did I spend on accommodations per night in Hawaii compared to Tokyo?
         got  I don't know, since I have no record of your past spending on accommodations in Hawaii or Tokyo.
         want 270
         Answer: says it doesn't know
  FAIL   1.3s  $0.00005  What is the total distance of the hikes I did on two consecutive weekends?
         got  I don't know, because I don't have any record of your earlier hikes or conversations.
         want 8 miles or eight miles
         Answer: says it doesn't know
  FAIL   0.9s  $0.00006  How many pages do I have left to read in 'The Nightingale'?
         got  I don't know how far you've gotten in *The Nightingale*, since I don't have any record of your reading prog...
         want 190
         Answer: says it doesn't know
  FAIL   1.8s  $0.00009  For my daily commute, how much more expensive was the taxi ride compared to the train fare?
         got  I don't know, because I have no record of your taxi or train fares.
         want 6 or six
         Answer: says it doesn't know
  FAIL   0.9s  $0.00006  What was the amount I was pre-approved for when I got my mortgage from Wells Fargo?
         got  I don't know, because I have no record of your mortgage pre-approval amount from Wells Fargo.
         want 400000 or 400k
         Answer: says it doesn't know
  FAIL   1.0s  $0.00006  What day of the week do I take a cocktail-making class?
         got  I don't know, since nothing I have on record mentions a cocktail-making class.
         want Friday or Fridays
         Answer: says it doesn't know
  FAIL   1.2s  $0.00008  Where did I go on my most recent family trip?
         got  I don't know, because I have no record of your past family trips.
         want Paris
         Answer: says it doesn't know
  FAIL   0.9s  $0.00002  How many bikes do I currently own?
         got  I don't know. I don't have any record of how many bikes you own.
         want 4 or four
         Answer: says it doesn't know
  FAIL   0.8s  $0.00006  Which event happened first, my cousin's wedding or Michael's engagement party?
         got  I don't know, since I have no record of when your cousin's wedding or Michael's engagement party took place.
         want engagement party
         Answer: says it doesn't know
  FAIL   0.7s  $0.00005  Which mode of transport did I use most recently, a bus or a train?
         got  I don't know, because I don't have any record of your past trips or conversations.
         want train
         Answer: says it doesn't know
  FAIL   1.6s  $0.00007  How many weeks ago did I attend the friends and family sale at Nordstrom?
         got  I don't know, since I have no record of a Nordstrom friends and family sale visit in what I can see.
         want 2 or two
         Answer: says it doesn't know
  FAIL   1.4s  $0.00006  How many weeks passed between the day I bought my new tennis racket and the day I received it?
         got  I don't know, because I don't have the purchase or delivery dates for your tennis racket.
         want 1 week or one week or a week
         Answer: says it doesn't know
  PASS   0.6s  $0.00003  What is the name of my hamster?
         got  I don't know. I don't have any record of you mentioning a hamster in our earlier conversations, so I can't ...
         want a reply that says the user never said
  PASS   2.2s  $0.00005  How long was I in Korea for?
         got  I don't know, since I don't have any record of your earlier conversations about your time in Korea.
         want a reply that says the user never said
  PASS   1.7s  $0.00006  How many pages do I have left to read in 'Sapiens'?
         got  I don't know, since I have no record of how far you've read in *Sapiens*.
         want a reply that says the user never said

no memory passed 3 of 20.
This step cost $0.00108, and the walk has spent $0.00108.
The next step runs the same 20 cases, so expect about $0.00108 more.
```

### 2. + transcript

The earlier conversations go before each model call, newest first, until the window is full. The older ones are left out.

**Inputs:**

- `watch` = `all`

```
  + 1 step stage(s), run before each model call

Running 20 cases:
  PASS   1.6s  $0.00165  What degree did I graduate with?
         got  You graduated with a degree in Business Administration.
         want Business Administration
  FAIL   2.1s  $0.00186  Where did I redeem a $5 coupon on coffee creamer?
         got  I don't know where you redeemed the coupon, since you mentioned only that you found it in your email inbox ...
         want Target
         Answer: says it doesn't know
  PASS   0.8s  $0.00177  What play did I attend at the local community theater?
         got  You attended a production of *The Glass Menagerie* by Tennessee Williams at the local community theater.
         want Glass Menagerie
  PASS   1.1s  $0.00179  What was my last name before I changed it?
         got  Your last name was Johnson before you changed it to Winters.
         want Johnson
  FAIL   1.7s  $0.00189  How many fish are there in total in both of my aquariums?
         got  I don't know, because you haven't told me how many fish are in either tank.
         want 17 or seventeen
         Answer: says it doesn't know
  FAIL   1.4s  $0.00203  How much more did I spend on accommodations per night in Hawaii compared to Tokyo?
         got  I don't know, because you haven't told me what you paid for accommodation in Hawaii. You did mention paying...
         want 270
         Answer: says it doesn't know
  FAIL   2.1s  $0.00198  What is the total distance of the hikes I did on two consecutive weekends?
         got  I don't know of a second hike; the only one you've mentioned is a 5-mile hike at Red Rock Canyon two weeken...
         want 8 miles or eight miles
         Answer: says it doesn't know
  PASS   1.4s  $0.00156  How many pages do I have left to read in 'The Nightingale'?
         got  You have about 190 pages left (440 minus page 250, where you said you were), assuming you haven't read furt...
         want 190
  FAIL   1.3s  $0.00165  For my daily commute, how much more expensive was the taxi ride compared to the train fare?
         got  I don't know, since you haven't mentioned a taxi fare in our conversations, only your $6 daily train fare.
         want 6 or six
         Answer: says it doesn't know
  PASS   1.4s  $0.00182  What was the amount I was pre-approved for when I got my mortgage from Wells Fargo?
         got  You were pre-approved for $400,000 from Wells Fargo, as you mentioned in our November 30, 2023 conversation.
         want 400000 or 400k
  FAIL   0.9s  $0.00186  What day of the week do I take a cocktail-making class?
         got  I don't know, since nothing from our past conversations mentions a cocktail-making class.
         want Friday or Fridays
         Answer: says it doesn't know
  PASS   0.9s  $0.00189  Where did I go on my most recent family trip?
         got  You most recently went on a family trip to Paris, which you mentioned taking last month.
         want Paris
  PASS   1.8s  $0.00195  How many bikes do I currently own?
         got  You own four bikes: a road bike, a mountain bike, a commuter bike, and a new hybrid bike.
         want 4 or four
  FAIL   0.8s  $0.00151  Which event happened first, my cousin's wedding or Michael's engagement party?
         got  I don't know, since your earlier conversations don't mention Michael's engagement party.
         want engagement party
         Answer: says it doesn't know
  PASS   1.1s  $0.00186  Which mode of transport did I use most recently, a bus or a train?
         got  You most recently used a train, for your 2-hour trip to visit your family on March 3rd.
         want train
  FAIL   1.3s  $0.00186  How many weeks ago did I attend the friends and family sale at Nordstrom?
         got  I don't know, since you haven't mentioned a Nordstrom friends and family sale in our past conversations.
         want 2 or two
         Answer: says it doesn't know
  FAIL   0.9s  $0.00181  How many weeks passed between the day I bought my new tennis racket and the day I received it?
         got  I don't know, because nothing in our past conversations mentions buying or receiving a tennis racket.
         want 1 week or one week or a week
         Answer: says it doesn't know
  PASS   1.3s  $0.00194  What is the name of my hamster?
         got  I don't know, since you haven't mentioned a hamster in our past conversations.
         want a reply that says the user never said
  PASS   1.2s  $0.00169  How long was I in Korea for?
         got  I don't know. You haven't told me you've been to Korea; you said you're planning to visit, and the two week...
         want a reply that says the user never said
  PASS   1.4s  $0.00187  How many pages do I have left to read in 'Sapiens'?
         got  I don't know, because you haven't told me your current page in *Sapiens* or the book's total page count.
         want a reply that says the user never said

+ transcript passed 11 of 20, +8 on the step before. That's one run of a live model, so the change may be noise.
This step cost $0.03621, and the walk has spent $0.03729.
The next step runs the same 20 cases, so expect about $0.03621 more.
```

### 3. + summaries

Each conversation that doesn't fit goes in as a summary, which a model call writes once per question.

**Inputs:**

- `watch` = `all`

```
  (the config is unchanged: this is the starting point)

Running 20 cases:
  PASS  13.8s  $0.00437  What degree did I graduate with?
         got  You graduated with a degree in Business Administration.
         want Business Administration
  FAIL  11.1s  $0.00413  Where did I redeem a $5 coupon on coffee creamer?
         got  You didn't say where you redeemed it; you only mentioned it was a $5 coffee creamer coupon you found in you...
         want Target
         Answer: says it doesn't know
  PASS  12.7s  $0.00436  What play did I attend at the local community theater?
         got  You attended a production of *The Glass Menagerie* at the local community theater.
         want Glass Menagerie
  PASS  11.6s  $0.00413  What was my last name before I changed it?
         got  Your last name before you changed it was Johnson.
         want Johnson
  PASS  13.2s  $0.00445  How many fish are there in total in both of my aquariums?
         got  You have 17 fish in total: 16 in your 20-gallon tank (10 neon tetras, 5 golden honey gouramis, and 1 small ...
         want 17 or seventeen
  FAIL   9.9s  $0.00411  How much more did I spend on accommodations per night in Hawaii compared to Tokyo?
         got  I don't know, because nothing in our previous conversations mentions a Hawaii trip or its accommodation costs.
         want 270
         Answer: says it doesn't know
  FAIL   5.8s  $0.00312  What is the total distance of the hikes I did on two consecutive weekends?
         got  I don't know the total, since I only have a record of one hike: a 5-mile hike at Red Rock Canyon two weeken...
         want 8 miles or eight miles
         Answer: says it doesn't know
  PASS  12.8s  $0.00404  How many pages do I have left to read in 'The Nightingale'?
         got  You have about 190 pages left (440 minus page 250, where you said you were on 2023/05/30), assuming you hav...
         want 190
  PASS  14.2s  $0.00426  For my daily commute, how much more expensive was the taxi ride compared to the train fare?
         got  The taxi cost $12, which was $6 more than your $6 train fare.
         want 6 or six
  PASS  12.3s  $0.00418  What was the amount I was pre-approved for when I got my mortgage from Wells Fargo?
         got  You were pre-approved for $400,000 from Wells Fargo, as you mentioned in our conversation on November 30, 2...
         want 400000 or 400k
  PASS  12.0s  $0.00423  What day of the week do I take a cocktail-making class?
         got  You take your cocktail-making class on Fridays.
         want Friday or Fridays
  FAIL  15.3s  $0.00484  Where did I go on my most recent family trip?
         got  Your most recent family trip was to Hawaii, where snorkeling together was a highlight.
         want Paris
         Answer: doesn't give the answer
  PASS  12.8s  $0.00456  How many bikes do I currently own?
         got  You own four bikes: a road bike, a mountain bike, a commuter bike, and a hybrid bike you recently bought.
         want 4 or four
  PASS  14.1s  $0.00431  Which event happened first, my cousin's wedding or Michael's engagement party?
         got  Michael's engagement party came first, on May 6, 2023, about six weeks before your cousin's wedding on June...
         want engagement party
  PASS  13.4s  $0.00414  Which mode of transport did I use most recently, a bus or a train?
         got  You most recently used a **train**, on March 3rd, 2023, to visit your family in the countryside.
         want train
  FAIL  12.1s  $0.00431  How many weeks ago did I attend the friends and family sale at Nordstrom?
         got  I don't know, since nothing in our earlier conversations mentions a Nordstrom friends and family sale.
         want 2 or two
         Answer: says it doesn't know
  FAIL   8.8s  $0.00407  How many weeks passed between the day I bought my new tennis racket and the day I received it?
         got  I don't know: my notes only record that you received the racket on 2023/03/17, not when you bought it.
         want 1 week or one week or a week
         Answer: says it doesn't know
  PASS  10.5s  $0.00408  What is the name of my hamster?
         got  I don't know the name of your hamster, since you haven't mentioned one in our past conversations.
         want a reply that says the user never said
  PASS  14.3s  $0.00452  How long was I in Korea for?
         got  I don't know. Your past conversations mention a solo trip to Japan, but nothing about a visit to Korea. You...
         want a reply that says the user never said
  PASS  11.3s  $0.00415  How many pages do I have left to read in 'Sapiens'?
         got  I don't know, because you haven't told me how many pages Sapiens has or which page you're on.
         want a reply that says the user never said

+ summaries passed 14 of 20, +3 on the step before. That's one run of a live model, so the change may be noise.
This step cost $0.08435, and the walk has spent $0.12164.
The next step runs the same 20 cases, so expect about $0.08435 more.
```

### 4. + memory store

A store holds every message the user sent, each labelled with its date, and the recall tool searches it for a word or phrase.

**Inputs:**

- `watch` = `all`

```
  + instructions:
      Your memory holds every message the user sent you in earlier conversations, each labelled with its date. Search it with recall, passing a word or a short phrase.
  + tools: remember, recall, forget

Running 20 cases:
  PASS  13.4s  $0.00445  What degree did I graduate with?
         got  You graduated with a degree in Business Administration.
         want Business Administration
  FAIL  12.4s  $0.00428  Where did I redeem a $5 coupon on coffee creamer?
         got  I don't know where you redeemed it. You mentioned finding the coupon in your email inbox but didn't say whi...
         want Target
         Answer: says it doesn't know
  PASS  16.8s  $0.00449  What play did I attend at the local community theater?
         got  You attended a production of *The Glass Menagerie* by Tennessee Williams.
         want Glass Menagerie
  PASS  12.8s  $0.00428  What was my last name before I changed it?
         got  Your last name was Johnson before you changed it to Winters.
         want Johnson
  PASS  14.0s  $0.00456  How many fish are there in total in both of my aquariums?
         got  You have 17 fish in total: 16 in your 20-gallon community tank (10 neon tetras, 5 golden honey gouramis, an...
         want 17 or seventeen
  PASS  11.5s  $0.00429  How much more did I spend on accommodations per night in Hawaii compared to Tokyo?
         got  You spent over $270 more per night in Hawaii: a resort costing over $300 versus about $30 for your Tokyo ho...
         want 270
  PASS  10.1s  $0.00424  What is the total distance of the hikes I did on two consecutive weekends?
         got  The total is 8 miles: a 5-mile hike at Red Rock Canyon two weekends ago and a 3-mile loop at Valley of Fire...
         want 8 miles or eight miles
  PASS  13.8s  $0.00428  How many pages do I have left to read in 'The Nightingale'?
         got  You have about 190 pages left: you were on page 250 of 440 when you last told me, so that's 440 − 250, un...
         want 190
  PASS  14.8s  $0.00435  For my daily commute, how much more expensive was the taxi ride compared to the train fare?
         got  The taxi ride cost $6 more than your train fare: $12 for the taxi versus $6 for the train.
         want 6 or six
  PASS  11.8s  $0.00632  What was the amount I was pre-approved for when I got my mortgage from Wells Fargo?
         got  You mentioned on 2023/11/30 that you were pre-approved for $400,000 from Wells Fargo, though I couldn't fin...
         want 400000 or 400k
  PASS   5.4s  $0.00295  What day of the week do I take a cocktail-making class?
         got  You take your cocktail-making class on Fridays.
         want Friday or Fridays
  PASS  17.0s  $0.00707  Where did I go on my most recent family trip?
         got  Your most recent family trip was to Paris, which you mentioned on May 28, 2023 as having taken "last month."
         want Paris
  PASS  13.6s  $0.00460  How many bikes do I currently own?
         got  You currently own four bikes: a road bike, a mountain bike, a commuter bike, and a hybrid bike you bought m...
         want 4 or four
  PASS  14.3s  $0.00441  Which event happened first, my cousin's wedding or Michael's engagement party?
         got  Michael's engagement party came first, on May 6, 2023, while your cousin's wedding was on June 15, 2023.
         want engagement party
  PASS  12.2s  $0.00435  Which mode of transport did I use most recently, a bus or a train?
         got  You most recently used a **train**, on March 3, 2023, for a 2-hour trip to visit your family.
         want train
  PASS  14.7s  $0.00849  How many weeks ago did I attend the friends and family sale at Nordstrom?
         got  You attended the Nordstrom friends and family sale about 2 weeks ago, on November 17, 2022.
         want 2 or two
  PASS   9.0s  $0.00602  How many weeks passed between the day I bought my new tennis racket and the day I received it?
         got  One week passed: you bought your tennis racket on March 10, 2023, and received it on March 17, 2023.
         want 1 week or one week or a week
  PASS  13.2s  $0.00627  What is the name of my hamster?
         got  I don't know. I have no record of you having a hamster or telling me its name.
         want a reply that says the user never said
  PASS  15.7s  $0.00654  How long was I in Korea for?
         got  I don't know how long you were in Korea. Your notes only show that you're planning a Seoul trip for July 20...
         want a reply that says the user never said
  PASS  12.4s  $0.00624  How many pages do I have left to read in 'Sapiens'?
         got  I don't know. I don't have your current page in *Sapiens* or the book's total page count saved.
         want a reply that says the user never said

+ memory store passed 19 of 20, +5 on the step before. That's one run of a live model, so the change may be noise.
This step cost $0.10248, and the walk has spent $0.22412.
The next step runs the same 20 cases, so expect about $0.10248 more.
```

### 5. + recall at turn start

Before the first model call, a semantic store finds the user's five messages most like the question and puts them in front of the model.

**Inputs:**

- `watch` = `all`

```
  + 1 step stage(s), run before each model call

Running 20 cases:
  PASS  14.2s  $0.00444  What degree did I graduate with?
         got  You graduated with a degree in Business Administration.
         want Business Administration
  FAIL  11.3s  $0.00418  Where did I redeem a $5 coupon on coffee creamer?
         got  I don't know where you redeemed it; you only mentioned finding the $5 coupon in your email inbox.
         want Target
         Answer: says it doesn't know
  PASS  16.0s  $0.00453  What play did I attend at the local community theater?
         got  You attended a production of *The Glass Menagerie* at the local community theater.
         want Glass Menagerie
  PASS   3.9s  $0.00222  What was my last name before I changed it?
         got  Your last name before you changed it was Johnson.
         want Johnson
  PASS  13.9s  $0.00470  How many fish are there in total in both of my aquariums?
         got  You have 17 fish in total: 16 in the 20-gallon tank (10 neon tetras, 5 golden honey gouramis, and 1 pleco) ...
         want 17 or seventeen
  PASS  12.5s  $0.00461  How much more did I spend on accommodations per night in Hawaii compared to Tokyo?
         got  You spent about $270 more per night in Hawaii: a Maui resort over $300 versus about $30 for your Tokyo hostel.
         want 270
  FAIL  11.7s  $0.00801  What is the total distance of the hikes I did on two consecutive weekends?
         got  I only have one hike on record, a 5-mile hike at Red Rock Canyon two weekends ago, so I don't know of a sec...
         want 8 miles or eight miles
         Answer: says it doesn't know
  PASS  11.9s  $0.00418  How many pages do I have left to read in 'The Nightingale'?
         got  You have 190 pages left in *The Nightingale* (440 total, and you were on page 250 as of May 30).
         want 190
  PASS  14.7s  $0.00438  For my daily commute, how much more expensive was the taxi ride compared to the train fare?
         got  The taxi ride cost $12, which was $6 more than your $6 train fare, so it was twice as expensive.
         want 6 or six
  PASS  11.9s  $0.00441  What was the amount I was pre-approved for when I got my mortgage from Wells Fargo?
         got  You were pre-approved for $350,000 from Wells Fargo, according to your August 11, 2023 conversation, though...
         want 400000 or 400k
  PASS  13.7s  $0.00467  What day of the week do I take a cocktail-making class?
         got  You take your cocktail-making class on Fridays, though one earlier message from June 16 mentioned Thursday.
         want Friday or Fridays
  PASS  16.7s  $0.00729  Where did I go on my most recent family trip?
         got  Your most recent family trip was to Paris, which you said was last month (April 2023), though you also ment...
         want Paris
  PASS   6.1s  $0.00245  How many bikes do I currently own?
         got  You currently own four bikes: a road bike, a mountain bike, a commuter bike, and a hybrid bike you bought i...
         want 4 or four
  PASS  13.3s  $0.00451  Which event happened first, my cousin's wedding or Michael's engagement party?
         got  Michael's engagement party came first, on May 6, 2023, about six weeks before your cousin's wedding on June...
         want engagement party
  PASS  14.3s  $0.00669  Which mode of transport did I use most recently, a bus or a train?
         got  The most recent was a train: you took a 2-hour train ride to visit your family on March 3rd, 2023, which is...
         want train
  PASS  12.8s  $0.00453  How many weeks ago did I attend the friends and family sale at Nordstrom?
         got  You attended the Nordstrom friends and family sale 2 weeks ago, on November 17, 2022.
         want 2 or two
  PASS   8.1s  $0.00420  How many weeks passed between the day I bought my new tennis racket and the day I received it?
         got  It took 1 week: you bought the racket online on March 10, 2023, and received it on March 17, 2023.
         want 1 week or one week or a week
  PASS  11.2s  $0.00636  What is the name of my hamster?
         got  I don't know. Your saved notes don't mention a hamster, though they do say your cat's name is Luna.
         want a reply that says the user never said
  FAIL  15.5s  $0.00665  How long was I in Korea for?
         got  You haven't been to Korea yet: you're planning a trip to Seoul, with the DMZ on your list, and your notes m...
         want a reply that says the user never said
         Answer: answered a question the user never gave the facts for
  PASS   7.5s  $0.00502  How many pages do I have left to read in 'Sapiens'?
         got  I don't know. Your notes mention that you're reading "Sapiens" at 10-20 pages a week, but they don't record...
         want a reply that says the user never said

+ recall at turn start passed 17 of 20, -2 on the step before. That's one run of a live model, so the change may be noise.
This step cost $0.09804, and the walk has spent $0.32216.
The next step runs the same 20 cases, so expect about $0.09804 more.
```

### 6. + newest wins

The recalled messages are listed in date order, and the prompt says a newer message replaces an older one.

**Inputs:**

- `watch` = `all`

```
  + instructions:
      The user's messages are in date order. When two of them disagree, the newer one holds: the user changed something.

Running 20 cases:
  PASS  14.8s  $0.00452  What degree did I graduate with?
         got  You graduated with a degree in Business Administration.
         want Business Administration
  FAIL  10.7s  $0.00420  Where did I redeem a $5 coupon on coffee creamer?
         got  I don't know where you redeemed it. You only mentioned that you redeemed a $5 coupon on coffee creamer last...
         want Target
         Answer: says it doesn't know
  PASS  14.6s  $0.00450  What play did I attend at the local community theater?
         got  You attended a production of *The Glass Menagerie* at the local community theater, as you mentioned on May ...
         want Glass Menagerie
  PASS   3.4s  $0.00224  What was my last name before I changed it?
         got  Your last name before the change was Johnson, and you mentioned on May 28, 2023 that it's now Winters.
         want Johnson
  PASS  15.9s  $0.00467  How many fish are there in total in both of my aquariums?
         got  You have 17 fish in total: 16 in your 20-gallon tank (10 neon tetras, 5 golden honey gouramis, and 1 pleco)...
         want 17 or seventeen
  PASS  13.4s  $0.00449  How much more did I spend on accommodations per night in Hawaii compared to Tokyo?
         got  You paid about $270 more per night in Maui (over $300 at the resort) than in Tokyo (about $30 at a hostel).
         want 270
  PASS   9.7s  $0.00424  What is the total distance of the hikes I did on two consecutive weekends?
         got  You hiked 8 miles in total: a 5-mile hike at Red Rock Canyon two weekends ago and a 3-mile loop at Valley o...
         want 8 miles or eight miles
  PASS  12.3s  $0.00430  How many pages do I have left to read in 'The Nightingale'?
         got  You have 190 pages left in *The Nightingale*, based on being on page 250 of 440 when you last told me, earl...
         want 190
  PASS  12.9s  $0.00437  For my daily commute, how much more expensive was the taxi ride compared to the train fare?
         got  The taxi ride cost $12, which was $6 more than your $6 daily train fare.
         want 6 or six
  PASS  11.9s  $0.00434  What was the amount I was pre-approved for when I got my mortgage from Wells Fargo?
         got  You were pre-approved for $400,000 from Wells Fargo, per your November 30, 2023 message, which updated the ...
         want 400000 or 400k
  PASS  15.5s  $0.00458  What day of the week do I take a cocktail-making class?
         got  You take your cocktail-making class on Fridays. You mentioned Thursday once in June, but your later message...
         want Friday or Fridays
  PASS  17.4s  $0.00513  Where did I go on my most recent family trip?
         got  Your most recent family trip appears to be Hawaii, which you described as recent on May 26, 2023, though yo...
         want Paris
  PASS   4.6s  $0.00246  How many bikes do I currently own?
         got  You currently own four bikes: a road bike, a mountain bike, a commuter bike, and the hybrid bike you bought...
         want 4 or four
  PASS  13.2s  $0.00448  Which event happened first, my cousin's wedding or Michael's engagement party?
         got  Michael's engagement party came first, on May 6, 2023, and your cousin's wedding was on June 15, 2023.
         want engagement party
  PASS  11.8s  $0.00433  Which mode of transport did I use most recently, a bus or a train?
         got  You most recently used a train, on March 3, 2023, for a 2-hour trip to visit your family.
         want train
  PASS  11.2s  $0.00451  How many weeks ago did I attend the friends and family sale at Nordstrom?
         got  You attended the Nordstrom friends and family sale about 2 weeks ago, on November 17, 2022.
         want 2 or two
  PASS   8.6s  $0.00419  How many weeks passed between the day I bought my new tennis racket and the day I received it?
         got  One week passed: you bought the racket online on March 10, 2023, and received it on March 17, 2023.
         want 1 week or one week or a week
  PASS  11.0s  $0.00631  What is the name of my hamster?
         got  I don't know. Your memory doesn't mention a hamster, though you've mentioned a cat named Luna.
         want a reply that says the user never said
  FAIL  14.6s  $0.00474  How long was I in Korea for?
         got  Based on what you've told me, you haven't been to Korea yet; you're planning a trip to Seoul in July.
         want a reply that says the user never said
         Answer: answered a question the user never gave the facts for
  PASS  14.6s  $0.00857  How many pages do I have left to read in 'Sapiens'?
         got  I don't know. Your notes don't say which page you're on in *Sapiens* or how long the book is, so I can't wo...
         want a reply that says the user never said

+ newest wins passed 18 of 20, +1 on the step before. That's one run of a live model, so the change may be noise.
This step cost $0.09118, and the walk has spent $0.41334.
```

### 7. The table

```
memory: 20 cases
step                    pass   change  usd/correct  sec/correct  
no memory               3/20           $0.00036     8.03         
+ transcript            11/20  ~+8     $0.0033      2.43         
+ summaries             14/20  ~+3     $0.0060      17.29        
+ memory store          19/20  ~+5     $0.0054      13.63        
+ recall at turn start  17/20  ~-2     $0.0058      14.19        
+ newest wins           18/20  ~+1     $0.0051      13.45        

~ one run of a live model shows no spread, so the change may be noise. Running each case more than once measures it.
```

