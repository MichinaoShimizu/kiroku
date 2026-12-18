/-!
# Splitting a session into active stretches (`Segments` in internal/core/session.go)

The view draws a session as bands of activity: `Segments` cuts the session's event times wherever more
than `gap` passes between two events in a row. Each band is `[start, end, count]`, and a band at least a
minute long (`end` is at least `start + 60`) so that it can be seen. This file models the loop as Go runs
it and proves, for every list of times:

* `segments_eq_runs`: the bands are exactly the runs of times split at every step longer than `gap`;
* `runs_flatten`: the runs, in order, are the times themselves, so no event is lost or counted twice
  (`counts_sum`: the counts add up to the number of events);
* `runs_close`, `runs_apart`: inside a run every step is at most `gap`, and between two runs the step is
  longer than `gap`, so a band is never cut where it shouldn't be, nor joined where it should be cut.

Times are integers here; Go uses `float64` seconds, which compare and subtract exactly for the integers
in `Vectors.lean`. Go's `Segments` needs at least one time (`Finish` returns no session without one), so
the model starts from the first time. `TestSegmentsMatchesModel` checks the Go code against
`testdata/proofs/segments.json`.
-/

namespace Kiroku.Segments

/-- One band: start, end (at least a minute after the start), number of events. -/
abbrev Band := Int × Int × Nat

/-- The loop in `Segments`, after `start, prev, n := times[0], times[0], 1`:

```go
for _, t := range times[1:] {
	if t-prev > gap {
		segs = append(segs, [3]float64{start, math.Max(prev, start+60), n})
		start, n = t, 0
	}
	prev, n = t, n+1
}
return append(segs, [3]float64{start, math.Max(prev, start+60), n})
```
-/
def segLoop (gap start prev : Int) (n : Nat) : List Int → List Band
  | [] => [(start, max prev (start + 60), n)]
  | t :: ts =>
    if t - prev > gap then (start, max prev (start + 60), n) :: segLoop gap t t 1 ts
    else segLoop gap start t (n + 1) ts

/-- `Segments(times, gap)` for times `t0 :: ts`. -/
def segments (gap t0 : Int) (ts : List Int) : List Band := segLoop gap t0 t0 1 ts

/-! ## Runs: the times, split at every step longer than `gap` -/

/-- Splits the times after `run` (the current run, whose last time is `prev`). -/
def runLoop (gap : Int) (run : List Int) (prev : Int) : List Int → List (List Int)
  | [] => [run]
  | t :: ts => if t - prev > gap then run :: runLoop gap [t] t ts else runLoop gap (run ++ [t]) t ts

def runs (gap t0 : Int) (ts : List Int) : List (List Int) := runLoop gap [t0] t0 ts

/-- The band drawn for a run. -/
def band (run : List Int) : Band :=
  let s := run.headD 0
  (s, max (run.getLastD 0) (s + 60), run.length)

theorem segLoop_eq (gap : Int) (ts : List Int) :
    ∀ (run : List Int) (start prev : Int) (n : Nat), run ≠ [] → run.headD 0 = start →
      run.getLastD 0 = prev → run.length = n →
      segLoop gap start prev n ts = (runLoop gap run prev ts).map band := by
  induction ts with
  | nil =>
    intro run start prev n _ hs hp hn
    subst hs hp hn
    simp [segLoop, runLoop, band]
  | cons t ts ih =>
    intro run start prev n hne hs hp hn
    simp only [segLoop, runLoop]
    split
    · simp only [List.map_cons, band, hs, hp, hn]
      exact congrArg _ (ih [t] t t 1 (by simp) rfl rfl rfl)
    · apply ih
      · simp
      · cases run with
        | nil => exact absurd rfl hne
        | cons a as => simpa using hs
      · simp [List.getLastD_eq_getLast?]
      · simp [hn]

/-- The bands are the runs' bands. -/
theorem segments_eq_runs (gap t0 : Int) (ts : List Int) :
    segments gap t0 ts = (runs gap t0 ts).map band :=
  segLoop_eq gap ts [t0] t0 t0 1 (by simp) rfl rfl rfl

theorem runLoop_flatten (gap : Int) (ts : List Int) :
    ∀ (run : List Int) (prev : Int), (runLoop gap run prev ts).flatten = run ++ ts := by
  induction ts with
  | nil => intro run prev; simp [runLoop]
  | cons t ts ih =>
    intro run prev
    simp only [runLoop]
    split
    · simp [ih]
    · simp [ih]

/-- The runs, put together in order, are the times. -/
theorem runs_flatten (gap t0 : Int) (ts : List Int) : (runs gap t0 ts).flatten = t0 :: ts := by
  simp [runs, runLoop_flatten]

/-- The counts of the bands add up to the number of events. -/
theorem counts_sum (gap t0 : Int) (ts : List Int) :
    ((segments gap t0 ts).map fun b => b.2.2).sum = ts.length + 1 := by
  rw [segments_eq_runs]
  have := congrArg List.length (runs_flatten gap t0 ts)
  rw [List.length_flatten] at this
  simpa [List.map_map, band, Function.comp_def] using this

theorem runLoop_nonempty (gap : Int) (ts : List Int) :
    ∀ (run : List Int) (prev : Int), run ≠ [] → ∀ r ∈ runLoop gap run prev ts, r ≠ [] := by
  induction ts with
  | nil => intro run prev h r hr; simp [runLoop] at hr; rw [hr]; exact h
  | cons t ts ih =>
    intro run prev h r hr
    simp only [runLoop] at hr
    split at hr
    · rcases List.mem_cons.1 hr with rfl | hr
      · exact h
      · exact ih [t] t (by simp) r hr
    · exact ih _ t (by simp) r hr

/-- Every run has at least one time. -/
theorem runs_nonempty (gap t0 : Int) (ts : List Int) : ∀ r ∈ runs gap t0 ts, r ≠ [] :=
  runLoop_nonempty gap ts [t0] t0 (by simp)

/-- Every step between consecutive times is at most `gap`. -/
def Close (gap : Int) : List Int → Prop
  | a :: b :: rest => b - a ≤ gap ∧ Close gap (b :: rest)
  | _ => True

theorem close_append (gap : Int) (run : List Int) (t : Int) (h : Close gap run)
    (ht : ∀ p, run.getLast? = some p → t - p ≤ gap) : Close gap (run ++ [t]) := by
  induction run with
  | nil => simp [Close]
  | cons a as ih =>
    cases as with
    | nil => simpa [Close] using ht a rfl
    | cons b bs =>
      simp only [Close] at h
      simp only [List.cons_append, Close]
      refine ⟨h.1, ?_⟩
      simpa using ih h.2 (by simpa [List.getLast?_cons_cons] using ht)

theorem runLoop_close (gap : Int) (ts : List Int) :
    ∀ (run : List Int) (prev : Int), Close gap run → run.getLast? = some prev →
      ∀ r ∈ runLoop gap run prev ts, Close gap r := by
  induction ts with
  | nil => intro run prev h _ r hr; simp [runLoop] at hr; rw [hr]; exact h
  | cons t ts ih =>
    intro run prev h hp r hr
    simp only [runLoop] at hr
    split at hr
    · rcases List.mem_cons.1 hr with rfl | hr
      · exact h
      · exact ih [t] t (by simp [Close]) rfl r hr
    · rename_i hgap
      refine ih _ t (close_append gap run t h ?_) (by simp) r hr
      intro p hp'
      rw [hp] at hp'
      cases hp'
      omega

/-- Inside a run, no step is longer than `gap`. -/
theorem runs_close (gap t0 : Int) (ts : List Int) : ∀ r ∈ runs gap t0 ts, Close gap r :=
  runLoop_close gap ts [t0] t0 (by simp [Close]) rfl

/-- Between two runs in a row, the step from the last time of one to the first of the next is longer
than `gap`. -/
def Apart (gap : Int) : List (List Int) → Prop
  | r1 :: r2 :: rest => (∀ a b, r1.getLast? = some a → r2.head? = some b → b - a > gap) ∧ Apart gap (r2 :: rest)
  | _ => True

theorem runLoop_apart (gap : Int) (ts : List Int) :
    ∀ (run : List Int) (prev : Int), run.getLast? = some prev → Apart gap (runLoop gap run prev ts) := by
  induction ts with
  | nil => intro run prev _; simp [runLoop, Apart]
  | cons t ts ih =>
    intro run prev hp
    simp only [runLoop]
    split
    · rename_i hgap
      have rest := ih [t] t rfl
      cases ts with
      | nil =>
        simp only [runLoop, Apart, and_true]
        intro a b ha hb
        rw [hp] at ha; cases ha; simp at hb; subst hb; omega
      | cons u us =>
        simp only [runLoop] at rest ⊢
        split
        · simp only [Apart]
          refine ⟨?_, ?_⟩
          · intro a b ha hb; rw [hp] at ha; cases ha; simp at hb; subst hb; omega
          · rename_i h; simpa [h] using rest
        · rename_i h
          simp only [h, ↓reduceIte] at rest
          -- the next run starts with t
          have hd : ∀ (run' : List Int) (p : Int) (xs : List Int), run'.head? = some t →
              ∀ r ∈ (runLoop gap run' p xs).head?, r.head? = some t := by
            intro run' p xs
            induction xs generalizing run' p with
            | nil => intro h r hr; simp [runLoop] at hr; rw [← hr]; exact h
            | cons x xs ihx =>
              intro h r hr
              simp only [runLoop] at hr
              split at hr
              · simp at hr; rw [← hr]; exact h
              · exact ihx _ _ (by cases run' <;> simp_all) r hr
          cases hnext : runLoop gap ([t] ++ [u]) u us with
          | nil => simp [Apart]
          | cons r2 rest' =>
            simp only [Apart]
            refine ⟨?_, by rw [hnext] at rest; exact rest⟩
            intro a b ha hb
            rw [hp] at ha; cases ha
            have := hd ([t] ++ [u]) u us (by simp) r2 (by rw [hnext]; simp)
            rw [this] at hb; cases hb; omega
    · exact ih _ t (by simp)

/-- Two runs in a row are more than `gap` apart. -/
theorem runs_apart (gap t0 : Int) (ts : List Int) : Apart gap (runs gap t0 ts) :=
  runLoop_apart gap ts [t0] t0 rfl

/-- A band is at least a minute long. -/
theorem band_long (run : List Int) : (band run).1 + 60 ≤ (band run).2.1 := by
  simp only [band]; omega

end Kiroku.Segments
