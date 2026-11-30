# analyst on haiku (claude-haiku-5-5), then sonnet (claude-sonnet-5-5)

A walk through analyst's ladder, one step at a time: what each step adds to the agent, what it passes on 20 cases, and what it costs.

## Walkthrough

### The job

analyst answers questions about Spoke, a year of a small city's bike share, by writing SQL and running it on a SQLite database.
Five tables: stations, bikes, members, trips and repairs. The data is dirty the way real data is. Codes stand for values, some codes are in the wrong case, March and April's trips use another date format, repair issues are typed with stray capitals and spaces, and one station has two ids.
A case passes when the answer's final query returns the same rows as the gold query, in the style of BIRD's execution accuracy, and its report states the answer.

The steps:
1. run_sql
2. + schema
3. + sample rows
4. + run check
5. + vote
6. + frontier on split

### 1. run_sql

The model gets one tool, run_sql, which runs a read-only query and returns up to 50 rows. It has to find the tables itself.

**Inputs:**

- `watch` = `all`

```
  + tools: run_sql

Running 20 cases:
  PASS   4.8s  $0.00075  How many trips started at stations in the Old Town district?
         got  Trips that started at Old Town stations: 568. | I joined `trips` to `stations` on the start station and fil...
         want 568
  PASS   9.8s  $0.00223  How many trips were taken on electric bikes in July 2025?
         got  There were 61 trips on electric bikes in July 2025. | Some `started_at` values use `DD/MM/YYYY HH:MM` inste...
         want 61
  PASS   5.0s  $0.00093  What percentage of trips were taken by walk-up riders, who have no membership? Round to two decimal places.
         got  Walk-up riders (trips with no member_id) account for 29.34% of all trips: 722 of 2,461. Every non-null memb...
         want 29.34
  PASS   3.6s  $0.00060  Which station had the most trips end there? Give its name.
         got  Union Bridge has the most trips ending there, with 128. The next closest stations are Abbey Road and Nelson...
         want Union Bridge
  PASS   6.9s  $0.00133  How many members on the student plan joined in 2024?
         got  Eleven members on the student plan joined in 2024. | The plan codes are inconsistent: the student plan appe...
         want 11
  PASS  18.1s  $0.00514  What was the average length of a trip by an annual member in June 2025, in minutes, rounded to one decimal place? Leave out trips whose bike was never docked.
         got  The average annual-member trip in June 2025 was 26.1 minutes, across 57 trips. | Three data issues affected...
         want 26.1
  PASS   9.7s  $0.00221  How much did walk-up riders pay in fares in August 2025, in dollars?
         got  Walk-up riders paid **$203.35** in fares in August 2025. | I treated walk-up riders as trips with no member...
         want 203.35
  PASS   3.8s  $0.00069  Which bike has had the most repairs? Give its id.
         got  Bike 14 has the most repairs, with 6. The next highest are bikes 15 and 7, with 5 each. | ```sql | SELECT b...
         want 14
  PASS   6.2s  $0.00100  How many electric bikes have a repair that is still open?
         got  Two electric bikes have an open repair: bike 24 (repair 1, reported 2025-12-23) and bike 36 (repair 6, repo...
         want 2
  PASS  23.0s  $0.00567  Which district had the most trips start there on a Saturday or Sunday?
         got  Harbour (H) had the most weekend trip starts, with 179. That count covers all 2,461 trips once the two time...
         want HARBOUR (H)
  PASS   2.6s  $0.00051  How many trips ended at the station they started from?
         got  Of the 2,461 trips, 870 ended at the station they started from. Six trips have no recorded end station, so ...
         want 870
  PASS   4.3s  $0.00085  Which kind of bike has the highest average fare per trip?
         got  Bike kind **C** has the highest average fare per trip, at about 203.7 cents (roughly $2.04) across 126 trip...
         want C
  PASS   3.1s  $0.00069  How many members took no trips at all?
         got  Four members have no trips. I counted members with no matching row in the trips table; that check returned ...
         want 4
  PASS  12.1s  $0.00285  In which month of 2025 did members on the monthly plan pay the most in fares? Give the month's number.
         got  Monthly-plan members paid the most in fares in May 2025 (month 5), at $157.20 across 107 trips. | To get th...
         want 5
  PASS   7.7s  $0.00140  What percentage of trips by members born before 1970 were on electric bikes? Round to two decimal places.
         got  About 26.61% of trips by members born before 1970 were on electric bikes: 103 of 387 trips. | I counted tri...
         want 26.61
  PASS   5.3s  $0.00145  On average, how many days did it take to fix a flat tyre? Round to two decimal places, and leave out repairs not yet fixed.
         got  It took an average of 3.23 days to fix a flat tyre. I matched the issue case-insensitively and ignored stra...
         want 3.23
  PASS  10.3s  $0.00217  How many trips started in April 2025?
         got  ```sql | SELECT COUNT(*) AS april_2025_trips | FROM trips | WHERE started_at GLOB '2025-04-*' | OR started_...
         want 158
  PASS  14.8s  $0.00227  How many trips started at Kings Cross station in 2025?
         got  Kings Cross had **104 trips starting in 2025**, counting both station records (ids 11 and 25) together. | -...
         want 104
  PASS   5.2s  $0.00076  How many repairs were for brakes?
         got  There were 26 brake repairs. The `issue` column has inconsistent casing and trailing spaces (for example "b...
         want 26
  PASS   9.0s  $0.00219  How many trips did members on the student plan take from January to March 2025?
         got  Members on the student plan took **48 trips** from January to March 2025. | Two data issues affected the co...
         want 48

run_sql passed 20 of 20.
This step cost $0.03567, and the walk has spent $0.03567.
The next step runs the same 20 cases, so expect about $0.03567 more.
```

### 2. + schema

The tables' CREATE statements go in the prompt.

**Inputs:**

- `watch` = `all`

```
  + instructions:
      The database's tables:
      
      CREATE TABLE stations (
        id INTEGER PRIMARY KEY,
        name TEXT NOT NULL,
        district TEXT NOT NULL,
        docks INTEGER NOT NULL,
        opened TEXT NOT NULL,
        closed TEXT
      );
      
      CREATE TABLE bikes (
        id INTEGER PRIMARY KEY,
        kind TEXT NOT NULL,
        in_service INTEGER NOT NULL,
        commissioned TEXT NOT NULL
      );
      
      CREATE TABLE members (
        id INTEGER PRIMARY KEY,
        plan TEXT NOT NULL,
        joined TEXT NOT NULL,
        birth_year INTEGER,
        home_station INTEGER REFERENCES stations(id)
      );
      
      CREATE TABLE trips (
        id INTEGER PRIMARY KEY,
        member_id INTEGER REFERENCES members(id),
        bike_id INTEGER NOT NULL REFERENCES bikes(id),
        start_station INTEGER NOT NULL REFERENCES stations(id),
        end_station INTEGER REFERENCES stations(id),
        started_at TEXT NOT NULL,
        ended_at TEXT,
        fare_cents INTEGER NOT NULL
      );
      
      CREATE TABLE repairs (
        id INTEGER PRIMARY KEY,
        bike_id INTEGER NOT NULL REFERENCES bikes(id),
        reported TEXT NOT NULL,
        issue TEXT NOT NULL,
        fixed TEXT
      );

Running 20 cases:
  PASS   2.7s  $0.00061  How many trips started at stations in the Old Town district?
         got  A total of 568 trips started at Old Town stations. The district is stored as "OLD TOWN (OT)", so I matched ...
         want 568
  PASS   6.5s  $0.00121  How many trips were taken on electric bikes in July 2025?
         got  There were **61** trips on electric bikes in July 2025. | I counted trips whose bike has kind `E` and whose...
         want 61
  PASS   5.7s  $0.00095  What percentage of trips were taken by walk-up riders, who have no membership? Round to two decimal places.
         got  About 29.34% of trips (722 of 2,461) were taken with no member attached, which I'm treating as walk-up. No ...
         want 29.34
  PASS   2.2s  $0.00043  Which station had the most trips end there? Give its name.
         got  The station with the most trips ending there is Union Bridge, with 128. The next closest, Abbey Road and Ne...
         want Union Bridge
  PASS   4.4s  $0.00097  How many members on the student plan joined in 2024?
         got  Eleven members on the student plan joined in 2024. | The schema doesn't define the plan codes, so I took "S...
         want 11
  PASS   7.4s  $0.00163  What was the average length of a trip by an annual member in June 2025, in minutes, rounded to one decimal place? Leave out trips whose bike was never docked.
         got  The average June 2025 trip by an annual member was 26.1 minutes, across 57 trips. | I counted members with ...
         want 26.1
  PASS  16.8s  $0.00529  How much did walk-up riders pay in fares in August 2025, in dollars?
         got  Walk-up riders paid **$203.35** in fares in August 2025, across 76 trips. | Walk-ups are trips with no memb...
         want 203.35
  PASS   1.7s  $0.00037  Which bike has had the most repairs? Give its id.
         got  Bike 14 has the most repairs, with 6. The next highest are bikes 15 and 7 with 5 each, so there is no tie f...
         want 14
  PASS   5.2s  $0.00119  How many electric bikes have a repair that is still open?
         got  Two electric bikes have a repair that is still open. | I treated an open repair as one with `fixed` NULL, a...
         want 2
  PASS  10.0s  $0.00215  Which district had the most trips start there on a Saturday or Sunday?
         got  Harbour had the most trips starting on a Saturday or Sunday, with 167. Old Town was second with 145. | The ...
         want HARBOUR (H)
  PASS   2.8s  $0.00044  How many trips ended at the station they started from?
         got  870 trips ended at the station they started from. This counts all 2,461 trips; 6 have no end station record...
         want 870
  PASS   2.5s  $0.00049  Which kind of bike has the highest average fare per trip?
         got  Kind **C** has the highest average fare per trip, at about 203.7 cents across 126 trips. Kind E averages ab...
         want C
  PASS   2.2s  $0.00042  How many members took no trips at all?
         got  Four members have no trips. I counted members with no matching row in `trips` using `NOT EXISTS`, which han...
         want 4
  PASS  14.5s  $0.00329  In which month of 2025 did members on the monthly plan pay the most in fares? Give the month's number.
         got  Members on the monthly plan paid the most in fares in **May 2025 (month 5)**, at 15,720 cents across 107 tr...
         want 5
  PASS   5.2s  $0.00093  What percentage of trips by members born before 1970 were on electric bikes? Round to two decimal places.
         got  About 26.61% of trips by members born before 1970 were on electric bikes. | I excluded trips with no member...
         want 26.61
  PASS   6.2s  $0.00147  On average, how many days did it take to fix a flat tyre? Round to two decimal places, and leave out repairs not yet fixed.
         got  On average, flat tyre repairs took **3.23 days** to fix, across 13 completed repairs. | I grouped the issue...
         want 3.23
  PASS   7.7s  $0.00195  How many trips started in April 2025?
         got  158 trips started in April 2025. | The `started_at` column uses two formats. 332 rows are written as DD/MM/...
         want 158
  PASS  11.1s  $0.00211  How many trips started at Kings Cross station in 2025?
         got  There were 104 trips that started at Kings Cross in 2025. | The database has two station records named "Kin...
         want 104
  PASS   3.6s  $0.00066  How many repairs were for brakes?
         got  There were 26 brake repairs. The `issue` column has inconsistent spelling and spacing, with "brakes", "Brak...
         want 26
  PASS  11.5s  $0.00287  How many trips did members on the student plan take from January to March 2025?
         got  Members on the student plan took **48 trips** from January to March 2025. | Two things shaped that count: |...
         want 48

+ schema passed 20 of 20, +0 on the step before. That's one run of a live model, so the change may be noise.
This step cost $0.02943, and the walk has spent $0.06510.
The next step runs the same 20 cases, so expect about $0.02943 more.
```

### 3. + sample rows

Three rows of each table go in the prompt, with every value of the text columns that have few, and the shapes the values of the others take.

**Inputs:**

- `watch` = `all`

```
  + instructions:
      Three rows of each table:
      
      stations:
      id | name | district | docks | opened | closed
      1 | Abbey Road | OLD TOWN (OT) | 22 | 2023-07-26 | NULL
      2 | Baker Lane | RIVERSIDE (R) | 24 | 2023-01-26 | NULL
      3 | Canal Walk | HARBOUR (H) | 16 | 2020-04-01 | NULL
      
      bikes:
      id | kind | in_service | commissioned
      1 | S | 1 | 2020-12-28
      2 | S | 1 | 2024-12-10
      3 | S | 1 | 2021-06-05
      
      members:
      id | plan | joined | birth_year | home_station
      1 | S | 02/01/2022 | 2001 | 3
      2 | M | 20/11/2023 | 1969 | 13
      3 | S | 06/04/2024 | NULL | 10
      
      trips:
      id | member_id | bike_id | start_station | end_station | started_at | ended_at | fare_cents
      1 | 150 | 47 | 11 | 11 | 2025-01-01 08:34:54 | 2025-01-01 08:57:27 | 0
      2 | 130 | 35 | 12 | 19 | 2025-01-01 21:50:35 | 2025-01-01 22:10:13 | 0
      3 | 179 | 48 | 1 | 1 | 2025-01-01 14:17:36 | 2025-01-01 16:09:32 | 2025
      
      repairs:
      id | bike_id | reported | issue | fixed
      1 | 24 | 2025-12-23 | lights | NULL
      2 | 46 | 2025-04-27 | lights | 2025-04-30
      3 | 48 | 2025-02-09 | brakes | 2025-02-11
      
      The text columns' values, or the shapes they take (9 is a digit, a is a letter):
      stations.district: 'HARBOUR (H)' (5), 'MARKET SQUARE (MS)' (4), 'NORTH HILL (NH)' (5), 'OLD TOWN (OT)' (6), 'RIVERSIDE (R)' (5)
      stations.opened: '9999-99-99' (25 rows)
      stations.closed: '2025-06-30' (1)
      bikes.kind: 'C' (3), 'E' (15), 'S' (42)
      bikes.commissioned: '9999-99-99' (60 rows)
      members.plan: 'A' (64), 'M' (105), 'S' (40), 'a' (5), 'm' (16), 's' (10)
      members.joined: '99/99/9999' (240 rows)
      trips.started_at: '99/99/9999 99:99' (332 rows), '9999-99-99 99:99:99' (2129 rows)
      trips.ended_at: '99/99/9999 99:99' (331 rows), '9999-99-99 99:99:99' (2124 rows)
      repairs.reported: '9999-99-99' (90 rows)
      repairs.issue: 'Battery' (1), 'Bell' (3), 'Brakes' (5), 'Flat tyre' (2), 'Lights' (2), 'battery' (1), 'bell' (12), 'bell ' (1), 'brakes' (17), 'brakes ' (4), 'chain' (10), 'chain ' (4), 'flat tyre' (9), 'flat tyre ' (2), 'lights' (12), 'lights ' (5)
      repairs.fixed: '9999-99-99' (83 rows)

Running 20 cases:
  PASS   3.0s  $0.00080  How many trips started at stations in the Old Town district?
         got  568 trips started at stations in the Old Town district. | I joined trips to stations on the start station a...
         want 568
  PASS   5.9s  $0.00145  How many trips were taken on electric bikes in July 2025?
         got  There were **61 trips** on electric bikes in July 2025. | I counted trips whose bike has kind `E` and whose...
         want 61
  PASS   3.2s  $0.00080  What percentage of trips were taken by walk-up riders, who have no membership? Round to two decimal places.
         got  About 29.34% of trips were taken without a membership. That's 722 of 2,461 trips with no `member_id`. Every...
         want 29.34
  PASS   3.3s  $0.00103  Which station had the most trips end there? Give its name.
         got  Union Bridge had the most trips ending there, with 128. The next closest was Abbey Road with 121. | ```sql ...
         want Union Bridge
  PASS   4.4s  $0.00080  How many members on the student plan joined in 2024?
         got  Eleven members on the student plan joined in 2024. | The plan column has mixed case (`S` and `s`), so I cou...
         want 11
  PASS   9.0s  $0.00206  What was the average length of a trip by an annual member in June 2025, in minutes, rounded to one decimal place? Leave out trips whose bike was never docked.
         got  The average was **26.1 minutes** across 57 trips. | I counted "annual" as plan `A`, and treated lowercase `...
         want 26.1
  PASS   6.5s  $0.00209  How much did walk-up riders pay in fares in August 2025, in dollars?
         got  Walk-up riders paid $203.35 in fares in August 2025. | I treated walk-up riders as trips with no member att...
         want 203.35
  PASS   2.1s  $0.00064  Which bike has had the most repairs? Give its id.
         got  Bike 14 has the most repairs, with 6. The next highest is bike 7 with 5, so there is no tie. | ```sql | SEL...
         want 14
  PASS   4.2s  $0.00090  How many electric bikes have a repair that is still open?
         got  Two electric bikes have a repair that is still open. | I counted repairs with no `fixed` date on bikes whos...
         want 2
  PASS   6.4s  $0.00157  Which district had the most trips start there on a Saturday or Sunday?
         got  Harbour (H) had the most trips starting on a weekend, with 179. I normalized both timestamp formats to date...
         want HARBOUR (H)
  PASS   3.1s  $0.00075  How many trips ended at the station they started from?
         got  Of the 2,461 trips, 870 ended at the station they started from. Six trips have no end station recorded and ...
         want 870
  PASS   4.0s  $0.00110  Which kind of bike has the highest average fare per trip?
         got  The bike kind with the highest average fare per trip is C, at about 203.69 cents (roughly $2.04) across 126...
         want C
  PASS   5.9s  $0.00116  How many members took no trips at all?
         got  Four members have no trips. Of the 240 members, 4 have no matching row in the trips table. I used a NOT EXI...
         want 4
  PASS   8.6s  $0.00212  In which month of 2025 did members on the monthly plan pay the most in fares? Give the month's number.
         got  May (month 5) is the answer: monthly-plan members paid 15,720 cents (about $157.20) in fares that month, th...
         want 5
  PASS   5.5s  $0.00145  What percentage of trips by members born before 1970 were on electric bikes? Round to two decimal places.
         got  About 26.61% of trips by members born before 1970 were on electric bikes. | I counted trips whose member ha...
         want 26.61
  PASS   4.2s  $0.00121  On average, how many days did it take to fix a flat tyre? Round to two decimal places, and leave out repairs not yet fixed.
         got  It took an average of 3.23 days to fix a flat tyre, across the 13 flat-tyre repairs that have a fix date. |...
         want 3.23
  PASS   4.6s  $0.00136  How many trips started in April 2025?
         got  April 2025 has 158 trips. The slash-format dates are day-first (197 rows have a day above 12), and the ISO-...
         want 158
  PASS   5.9s  $0.00149  How many trips started at Kings Cross station in 2025?
         got  A total of 104 trips started at Kings Cross in 2025: 50 from the original station (id 11, open until 2025-0...
         want 104
  PASS   2.9s  $0.00071  How many repairs were for brakes?
         got  There were 26 brake repairs. The `issue` column has inconsistent spelling and trailing spaces (for example ...
         want 26
  PASS   9.0s  $0.00212  How many trips did members on the student plan take from January to March 2025?
         got  Members on the student plan took **48 trips** from January to March 2025. | Two data issues shaped this cou...
         want 48

+ sample rows passed 20 of 20, +0 on the step before. That's one run of a live model, so the change may be noise.
This step cost $0.02561, and the walk has spent $0.09071.
The next step runs the same 20 cases, so expect about $0.02561 more.
```

### 4. + run check

A turn-end hook runs the answer's final query, and refuses an answer with no query, a query that fails, or one that returns nothing.

**Inputs:**

- `watch` = `all`

```
  + 1 turn-end hook(s), which can send an answer back

Running 20 cases:
  PASS   2.6s  $0.00074  How many trips started at stations in the Old Town district?
         got  A total of 568 trips started at Old Town stations. The district column has one clean spelling, 'OLD TOWN (O...
         want 568
  PASS   6.2s  $0.00158  How many trips were taken on electric bikes in July 2025?
         got  There were 61 trips on electric bikes in July 2025. I matched electric bikes by `bikes.kind = 'E'` and coun...
         want 61
  PASS   4.0s  $0.00081  What percentage of trips were taken by walk-up riders, who have no membership? Round to two decimal places.
         got  About 29.34% of trips (722 of 2,461) have no member attached, so they are walk-up rides. The count shows no...
         want 29.34
  PASS   2.7s  $0.00069  Which station had the most trips end there? Give its name.
         got  The station with the most trips ending there is Union Bridge (station 21), with 128 trips. The next closest...
         want Union Bridge
  PASS   5.4s  $0.00120  How many members on the student plan joined in 2024?
         got  Eleven members on the student plan joined in 2024. | I took the student plan to be code `S`, since the plan...
         want 11
  PASS  11.5s  $0.00418  What was the average length of a trip by an annual member in June 2025, in minutes, rounded to one decimal place? Leave out trips whose bike was never docked.
         got  The average June 2025 trip by an annual member was 26.1 minutes, across 57 trips. | I counted plan codes `A...
         want 26.1
  PASS   5.8s  $0.00181  How much did walk-up riders pay in fares in August 2025, in dollars?
         got  Walk-up riders paid **$203.35** in fares in August 2025. | I treated walk-up riders as trips with no member...
         want 203.35
  PASS   2.0s  $0.00063  Which bike has had the most repairs? Give its id.
         got  Bike 14 has the most repairs, with 6 logged. The next highest is 5, so there is no tie. | ```sql | SELECT b...
         want 14
  PASS   3.5s  $0.00087  How many electric bikes have a repair that is still open?
         got  Two electric bikes have a repair that is still open: bike 24 and bike 36. A repair counts as open when its ...
         want 2
  PASS   6.8s  $0.00158  Which district had the most trips start there on a Saturday or Sunday?
         got  Harbour had the most weekend trip starts, with 179. The answer comes from both timestamp formats: the slash...
         want HARBOUR (H)
  PASS   3.7s  $0.00083  How many trips ended at the station they started from?
         got  **870 trips** ended at the station they started from. | I compared `start_station` and `end_station` across...
         want 870
  PASS   4.9s  $0.00126  Which kind of bike has the highest average fare per trip?
         got  Kind **C** has the highest average fare per trip, at about 203.7 cents (roughly $2.04). E bikes average abo...
         want C
  PASS   3.1s  $0.00079  How many members took no trips at all?
         got  Four members have no trips. I checked this two ways, a `NOT EXISTS` lookup and a `NOT IN` lookup that skips...
         want 4
  PASS   7.6s  $0.00190  In which month of 2025 did members on the monthly plan pay the most in fares? Give the month's number.
         got  May (month 5) had the highest monthly-plan fares in 2025, at 15,720 cents across 107 trips. I combined the ...
         want 5
  PASS   4.9s  $0.00129  What percentage of trips by members born before 1970 were on electric bikes? Round to two decimal places.
         got  About 26.61% of trips by members born before 1970 were on electric bikes. I counted trips joined to members...
         want 26.61
  PASS   3.5s  $0.00091  On average, how many days did it take to fix a flat tyre? Round to two decimal places, and leave out repairs not yet fixed.
         got  Across all 13 fixed flat-tyre repairs (spelling and trailing-space variants of "flat tyre" combined), the a...
         want 3.23
  PASS   7.4s  $0.00208  How many trips started in April 2025?
         got  There were 158 trips that started in April 2025. | The `started_at` column uses two formats. Most rows are ...
         want 158
  PASS   6.2s  $0.00180  How many trips started at Kings Cross station in 2025?
         got  A total of 104 trips started at Kings Cross in 2025. | The database has two station records named "Kings Cr...
         want 104
  PASS   2.8s  $0.00073  How many repairs were for brakes?
         got  There were 26 brake repairs. The `issue` column has inconsistent capitalization and trailing spaces, so I m...
         want 26
  PASS   5.9s  $0.00137  How many trips did members on the student plan take from January to March 2025?
         got  Members on the student plan (plan code S, in either case) took 48 trips starting from January to March 2025...
         want 48

+ run check passed 20 of 20, +0 on the step before. That's one run of a live model, so the change may be noise.
This step cost $0.02705, and the walk has spent $0.11776.
The next step runs the same 20 cases, so expect about $0.02705 more.
```

### 5. + vote

Each question runs three times, through agent.Consensus, and the answer whose rows most drafts share wins.

**Inputs:**

- `watch` = `all`

```
  (the config is unchanged: this is the starting point)
  runs each case its own way from here (Driver)

Running 20 cases:
  PASS   9.4s  $0.00242  How many trips started at stations in the Old Town district?
         got  A total of 568 trips started at Old Town stations. The district has six stations, and the district labels a...
         want 568
  PASS  18.0s  $0.00528  How many trips were taken on electric bikes in July 2025?
         got  There were **61** trips on electric bikes in July 2025. | I counted trips joined to bikes with kind `E`, wh...
         want 61
  PASS  12.4s  $0.00308  What percentage of trips were taken by walk-up riders, who have no membership? Round to two decimal places.
         got  About 29.34% of trips were taken by walk-up riders. The database has 2,461 trips, and 722 of them have no m...
         want 29.34
  PASS   8.4s  $0.00241  Which station had the most trips end there? Give its name.
         got  Union Bridge had the most trips end there, with 128. Trips with no end station were excluded. The next clos...
         want Union Bridge
  PASS  17.0s  $0.00336  How many members on the student plan joined in 2024?
         got  Eleven members on the student plan joined in 2024. | The plan codes are not consistently capitalised: 'S' a...
         want 11
  PASS  34.5s  $0.00891  What was the average length of a trip by an annual member in June 2025, in minutes, rounded to one decimal place? Leave out trips whose bike was never docked.
         got  The average annual-member trip in June 2025 was 26.1 minutes, across 57 trips. | I counted annual members a...
         want 26.1
  PASS  20.3s  $0.00636  How much did walk-up riders pay in fares in August 2025, in dollars?
         got  Walk-up riders (trips with no member account) paid $203.35 in fares in August 2025. That comes from 76 trip...
         want 203.35
  PASS   6.1s  $0.00192  Which bike has had the most repairs? Give its id.
         got  Bike 14 has the most repairs, with 6 on record. The next highest is bike 7 with 5, so there is no tie. | ``...
         want 14
  PASS  12.5s  $0.00274  How many electric bikes have a repair that is still open?
         got  Two electric bikes have an open repair: bike 24 (lights, reported 2025-12-23) and bike 36 (lights, reported...
         want 2
  PASS  19.2s  $0.00490  Which district had the most trips start there on a Saturday or Sunday?
         got  HARBOUR (H) had the most trips starting on a weekend, with 179 weekend starts. Old Town was second with 163...
         want HARBOUR (H)
  PASS   8.7s  $0.00221  How many trips ended at the station they started from?
         got  A total of 870 trips ended at the station they started from. That is about 35% of the 2,461 trips. Six trip...
         want 870
  PASS  13.8s  $0.00342  Which kind of bike has the highest average fare per trip?
         got  Bike kind **C** has the highest average fare per trip, at about 203.7 cents (roughly $2.04) across 126 trip...
         want C
  PASS   9.7s  $0.00229  How many members took no trips at all?
         got  Four members have no trips. I counted members with no matching row in `trips` using `NOT EXISTS`, which han...
         want 4
  PASS  29.5s  $0.00826  In which month of 2025 did members on the monthly plan pay the most in fares? Give the month's number.
         got  May (month 5) was the highest-fare month for monthly-plan members in 2025, at 15,720 cents (about $157.20)....
         want 5
  PASS  13.0s  $0.00355  What percentage of trips by members born before 1970 were on electric bikes? Round to two decimal places.
         got  Of the 387 trips by members born before 1970 that have a valid bike record, 103 were on electric bikes, whi...
         want 26.61
  PASS  10.5s  $0.00282  On average, how many days did it take to fix a flat tyre? Round to two decimal places, and leave out repairs not yet fixed.
         got  It took an average of 3.23 days to fix a flat tyre, across the 13 flat-tyre repairs that have a fix date. |...
         want 3.23
  PASS  20.7s  $0.00533  How many trips started in April 2025?
         got  158 trips started in April 2025. | The `started_at` column uses two formats. Most rows are ISO (`YYYY-MM-DD...
         want 158
  PASS  19.6s  $0.00575  How many trips started at Kings Cross station in 2025?
         got  A total of 104 trips started at Kings Cross in 2025. | The database has two station records named Kings Cro...
         want 104
  PASS   8.8s  $0.00214  How many repairs were for brakes?
         got  There were 26 brake repairs. The `issue` column has inconsistent capitalization and trailing spaces ("Brake...
         want 26
  PASS  26.2s  $0.00604  How many trips did members on the student plan take from January to March 2025?
         got  Members on the student plan made **48 trips** from January to March 2025. | I counted plan codes `S` and `s...
         want 48

+ vote passed 20 of 20, +0 on the step before. That's one run of a live model, so the change may be noise.
This step cost $0.08320, and the walk has spent $0.20096.
The next step runs the same 20 cases, so expect about $0.08320 more.
```

### 6. + frontier on split

When no two drafts agree, a bigger model answers the question instead. Set it as the second entry of MODELS=, such as MODELS=haiku,sonnet.

**Inputs:**

- `watch` = `all`

```
  (the config is unchanged: this is the starting point)
  runs each case its own way from here (Driver)

Running 20 cases:
  PASS   9.2s  $0.00238  How many trips started at stations in the Old Town district?
         got  568 trips started at stations in the Old Town district. | I joined trips to stations on the start station a...
         want 568
  PASS  18.8s  $0.00516  How many trips were taken on electric bikes in July 2025?
         got  There were 61 trips on electric bikes in July 2025. | Trip start times come in two formats: ISO (`2025-07-0...
         want 61
  PASS   9.1s  $0.00222  What percentage of trips were taken by walk-up riders, who have no membership? Round to two decimal places.
         got  About 29.34% of trips were taken by walk-up riders. That is 722 of 2,461 trips, counted as trips with no me...
         want 29.34
  PASS  10.1s  $0.00203  Which station had the most trips end there? Give its name.
         got  Union Bridge had the most trips end there, with 128. The next highest was Abbey Road with 121, so there is ...
         want Union Bridge
  PASS  17.3s  $0.00365  How many members on the student plan joined in 2024?
         got  Eleven members on the student plan joined in 2024. | I counted plan `S` and included the lowercase `s` entr...
         want 11
  PASS  33.0s  $0.00847  What was the average length of a trip by an annual member in June 2025, in minutes, rounded to one decimal place? Leave out trips whose bike was never docked.
         got  The average annual-member trip in June 2025 was 26.1 minutes. | I treated plan codes 'A' and 'a' as annual,...
         want 26.1
  PASS  20.9s  $0.00624  How much did walk-up riders pay in fares in August 2025, in dollars?
         got  Walk-up riders paid **$203.35** in fares in August 2025, across 76 trips with no member account. | I treate...
         want 203.35
  PASS   6.2s  $0.00192  Which bike has had the most repairs? Give its id.
         got  Bike 14 has the most repairs, with 6 logged. The next highest is bike 7 with 5, so there is no tie. | ```sq...
         want 14
  PASS  11.0s  $0.00255  How many electric bikes have a repair that is still open?
         got  Two electric bikes have a repair that is still open. | I counted distinct bikes with `kind = 'E'` that have...
         want 2
  PASS  23.9s  $0.00626  Which district had the most trips start there on a Saturday or Sunday?
         got  Harbour (H) had the most trips starting on a Saturday or Sunday, with 179. Old Town was second with 163, an...
         want HARBOUR (H)
  PASS  10.6s  $0.00292  How many trips ended at the station they started from?
         got  870 trips ended at the station they started from. Of the 2,461 trips, 6 have no end station recorded and ar...
         want 870
  PASS  10.5s  $0.00264  Which kind of bike has the highest average fare per trip?
         got  Kind C has the highest average fare per trip, at about 203.7 cents (about $2.04) across 126 trips. For comp...
         want C
  PASS  10.1s  $0.00229  How many members took no trips at all?
         got  Four members have no trips. I counted members with no matching row in `trips` using `NOT EXISTS`, which cor...
         want 4
  PASS  24.0s  $0.00572  In which month of 2025 did members on the monthly plan pay the most in fares? Give the month's number.
         got  In 2025, members on the monthly plan paid the most in fares in May, which is month **5**, with 15,720 cents...
         want 5
  PASS  14.0s  $0.00391  What percentage of trips by members born before 1970 were on electric bikes? Round to two decimal places.
         got  Among trips by members born before 1970, 103 of 387 were on electric bikes, which is 26.61%. | I joined tri...
         want 26.61
  PASS   9.9s  $0.00263  On average, how many days did it take to fix a flat tyre? Round to two decimal places, and leave out repairs not yet fixed.
         got  On average, flat tyre repairs took **3.23 days** from report to fix, across the 13 flat-tyre repairs that h...
         want 3.23
  PASS  24.2s  $0.00588  How many trips started in April 2025?
         got  158 trips started in April 2025. | The `started_at` column uses two formats. Every April 2025 trip is store...
         want 158
  PASS  18.3s  $0.00499  How many trips started at Kings Cross station in 2025?
         got  Both stations are named "Kings Cross" (id 11 until 2025-06-30, and id 25 from 2025-07-01). Trip start times...
         want 104
  PASS   7.6s  $0.00209  How many repairs were for brakes?
         got  There were 26 brake repairs. The `issue` column has inconsistent capitalization and trailing spaces (for ex...
         want 26
  PASS  32.0s  $0.00750  How many trips did members on the student plan take from January to March 2025?
         got  There were 48 trips by student-plan members that started from January to March 2025. | I counted members wh...
         want 48

+ frontier on split passed 20 of 20, +0 on the step before. That's one run of a live model, so the change may be noise.
This step cost $0.08143, and the walk has spent $0.28239.
```

### 7. The table

```
analyst: 20 cases
step                 pass   change  usd/correct  sec/correct  
run_sql              20/20          $0.0018      8.27         
+ schema             20/20  ~+0     $0.0015      6.50         
+ sample rows        20/20  ~+0     $0.0013      5.09         
+ run check          20/20  ~+0     $0.0014      5.03         
+ vote               20/20  ~+0     $0.0042      15.91        
+ frontier on split  20/20  ~+0     $0.0041      16.05        

~ one run of a live model shows no spread, so the change may be noise. Running each case more than once measures it.
```

