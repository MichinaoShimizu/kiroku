import Kiroku.Replies

/-!
# How long the agent worked on a prompt, and how long you kept it waiting (`promptTimes` in internal/core/session.go)

For each prompt, the view shows how long the agent worked on it (Work) and how long it then waited for
you (Wait). `promptTimes` takes, as the end of the agent's work, the last time the agent was active
after the prompt and before the next later prompt. It finds "the next later prompt" with a monotonic
stack, walking the prompts from the end, and the last active time with `sort.Search`. This file models
both steps as Go runs them and proves, for every input:

* `nexts_correct`: the stack gives, for each prompt, the time of the first prompt after it in the session
  that is later than it (prompts without a time, or with time 0, are skipped), or none;
* `promptTimes_work`: when the agent was active after the prompt and before that next prompt, Work is
  from the prompt to the last such time, and Wait from there to the next prompt (0 when there is no
  later prompt);
* `promptTimes_idle`: when the agent wasn't active in between, both are 0; and a prompt without a time
  gets 0 for both (`promptTimes_untimed`).

Prompts at the same time have the same next later prompt, so they get the same Work and Wait. The view
shows them per prompt and never adds them up, so nothing is counted twice.

Times are integers here, so Go's `Round(x, 0)` changes nothing; Go's `float64` times are never NaN
(`core.ParseTS`, `core.Num`). `TestPromptTimesMatchesModel` checks the Go code against
`testdata/proofs/prompttimes.json`.
-/

namespace Kiroku.PromptTimes

open Kiroku.Replies (search search_spec)

/-- A prompt's time, when it has one: Go skips `nil` and 0. -/
def timeOf : Option Int → Option Int
  | some t => if t = 0 then none else some t
  | none => none

/-! ## The next later prompt -/

/-- The time of the first prompt in `l` that has a time later than `p`. -/
def firstGt (p : Int) : List (Option Int) → Option Int
  | [] => none
  | x :: xs =>
    match timeOf x with
    | some t => if p < t then some t else firstGt p xs
    | none => firstGt p xs

/-- Pops the times that are not later than `t` off the stack (top first). -/
def popTo (t : Int) (st : List Int) : List Int := st.dropWhile fun s => decide (s ≤ t)

/-- The loop that finds `nexts`, walking the prompts from the end with a stack (top first here; the top
is the end of the slice in Go):

```go
for i := len(out) - 1; i >= 0; i-- {
	nexts[i] = math.Inf(1)
	if out[i].T == nil || *out[i].T == 0 {
		continue
	}
	p := *out[i].T
	for len(stack) > 0 && stack[len(stack)-1] <= p {
		stack = stack[:len(stack)-1]
	}
	if len(stack) > 0 {
		nexts[i] = stack[len(stack)-1]
	}
	stack = append(stack, p)
}
```
It returns `nexts` (none for `+Inf`) and the stack left after the first prompt. -/
def loop : List (Option Int) → List (Option Int) × List Int
  | [] => ([], [])
  | x :: xs =>
    let (ns, st) := loop xs
    match timeOf x with
    | some t => ((popTo t st).head? :: ns, t :: popTo t st)
    | none => (none :: ns, st)

/-- What the stack holds after the prompts `l`, top first. -/
def stack : List (Option Int) → List Int
  | [] => []
  | x :: xs =>
    match timeOf x with
    | some t => t :: popTo t (stack xs)
    | none => stack xs

theorem loop_snd (l : List (Option Int)) : (loop l).2 = stack l := by
  induction l with
  | nil => rfl
  | cons x xs ih => simp only [loop, stack, ih]; split <;> rfl

/-- Popping to `t` and then to a later `p` is popping to `p`. -/
theorem popTo_popTo {t p : Int} (h : t ≤ p) (st : List Int) : popTo p (popTo t st) = popTo p st := by
  induction st with
  | nil => rfl
  | cons s ss ih =>
    simp only [popTo, List.dropWhile_cons] at ih ⊢
    by_cases hs : s ≤ t
    · have : s ≤ p := Int.le_trans hs h
      simp only [hs, this, decide_true, ↓reduceIte]
      exact ih
    · simp only [hs, decide_false, Bool.false_eq_true, ↓reduceIte]
      rw [List.dropWhile_cons]

/-- The heart of the monotonic stack: after popping everything not later than `p`, the top is the first
prompt later than `p`. -/
theorem head_popTo_stack (p : Int) (l : List (Option Int)) : (popTo p (stack l)).head? = firstGt p l := by
  induction l with
  | nil => rfl
  | cons x xs ih =>
    simp only [stack, firstGt]
    split
    · rename_i t _
      by_cases hpt : p < t
      · simp [popTo, hpt, Int.not_le.2 hpt]
      · have htp : t ≤ p := Int.not_lt.1 hpt
        simp only [hpt, ↓reduceIte, ← ih]
        rw [show popTo p (t :: popTo t (stack xs)) = popTo p (popTo t (stack xs)) by
          simp [popTo, htp]]
        rw [popTo_popTo htp]
    · exact ih

/-- What `nexts` should be: for each prompt with a time, the first later prompt after it. -/
def nextsSpec : List (Option Int) → List (Option Int)
  | [] => []
  | x :: xs =>
    (match timeOf x with
     | some t => firstGt t xs
     | none => none) :: nextsSpec xs

theorem loop_fst (l : List (Option Int)) : (loop l).1 = nextsSpec l := by
  induction l with
  | nil => rfl
  | cons x xs ih =>
    have h2 := loop_snd xs
    simp only [loop, nextsSpec]
    split
    · rename_i t _
      rw [← ih, ← head_popTo_stack t xs, ← h2]
    · simp only [ih]

/-- The stack finds, for prompt `i` with time `p`, the first prompt after it whose time is later than `p`. -/
theorem nexts_correct (l : List (Option Int)) (i : Nat) (x : Option Int) (hx : l[i]? = some x) :
    (loop l).1[i]? = some (match timeOf x with
      | some p => firstGt p (l.drop (i + 1))
      | none => none) := by
  rw [loop_fst]
  induction l generalizing i with
  | nil => simp at hx
  | cons y ys ih =>
    cases i with
    | zero => simp at hx; subst hx; simp [nextsSpec]
    | succ i => simpa [nextsSpec] using ih i hx

/-! ## The last time the agent was active before the next prompt -/

def insertI (x : Int) : List Int → List Int
  | [] => [x]
  | y :: ys => if x ≤ y then x :: y :: ys else y :: insertI x ys

/-- `sort.Float64s`: the times in order (for numbers, any sort gives this list). -/
def sortI : List Int → List Int
  | [] => []
  | x :: xs => insertI x (sortI xs)

theorem mem_insertI {x y : Int} {l : List Int} : y ∈ insertI x l ↔ y = x ∨ y ∈ l := by
  induction l with
  | nil => simp [insertI]
  | cons z zs ih =>
    unfold insertI
    split
    · simp
    · simp only [List.mem_cons, ih, or_left_comm]

theorem mem_sortI {y : Int} {l : List Int} : y ∈ sortI l ↔ y ∈ l := by
  induction l with
  | nil => simp [sortI]
  | cons x xs ih => simp [sortI, mem_insertI, ih]

theorem sorted_insertI {x : Int} {l : List Int} (hl : l.Pairwise (· ≤ ·)) :
    (insertI x l).Pairwise (· ≤ ·) := by
  induction l with
  | nil => simp [insertI]
  | cons y ys ih =>
    rw [List.pairwise_cons] at hl
    unfold insertI
    split
    · rename_i hxy
      refine List.pairwise_cons.2 ⟨?_, List.pairwise_cons.2 hl⟩
      intro z hz
      rcases List.mem_cons.1 hz with rfl | hz
      · exact hxy
      · exact Int.le_trans hxy (hl.1 z hz)
    · rename_i hxy
      refine List.pairwise_cons.2 ⟨?_, ih hl.2⟩
      intro z hz
      rcases mem_insertI.1 hz with rfl | hz
      · omega
      · exact hl.1 z hz

theorem sorted_sortI (l : List Int) : (sortI l).Pairwise (· ≤ ·) := by
  induction l with
  | nil => simp [sortI]
  | cons x xs ih => exact sorted_insertI ih

/-- `a` is before the next prompt (any time is, when there is no later prompt). -/
def Before (next : Option Int) (a : Int) : Prop :=
  match next with
  | some n => a < n
  | none => True

/-- `agent[k] >= next` (false for `next = +Inf`). -/
def atOrAfter (s : List Int) (next : Option Int) (k : Nat) : Bool :=
  match next with
  | some n => decide (n ≤ s.getD k 0)
  | none => false

def searchNext (s : List Int) (next : Option Int) : Nat := search s.length (atOrAfter s next)

/-- `j := sort.Search(len(agent), func(k int) bool { return agent[k] >= next }) - 1`: the last active time
before `next`, if any. -/
def lastBefore (s : List Int) (next : Option Int) : Option Int :=
  if searchNext s next = 0 then none else some (s.getD (searchNext s next - 1) 0)

theorem atOrAfter_iff {s : List Int} {next : Option Int} {k : Nat} (hk : k < s.length) :
    atOrAfter s next k = true ↔ ¬ Before next s[k] := by
  cases next <;> simp [atOrAfter, Before, List.getD_eq_getElem?_getD, List.getElem?_eq_getElem hk]

theorem lastBefore_spec {s : List Int} (hs : s.Pairwise (· ≤ ·)) (next : Option Int) :
    (lastBefore s next = none → ∀ a ∈ s, ¬ Before next a) ∧
    (∀ A, lastBefore s next = some A → A ∈ s ∧ Before next A ∧ ∀ a ∈ s, Before next a → a ≤ A) := by
  have hsorted := List.pairwise_iff_getElem.1 hs
  have mono : ∀ a b, a ≤ b → b < s.length → atOrAfter s next a = true → atOrAfter s next b = true := by
    intro a b hab hb ha
    rw [atOrAfter_iff (by omega)] at ha
    rw [atOrAfter_iff hb]
    intro hbb
    apply ha
    rcases Nat.lt_or_eq_of_le hab with hab | rfl
    · have := hsorted a b (by omega) hb hab
      cases next with
      | none => trivial
      | some n => simp only [Before] at hbb ⊢; exact Int.lt_of_le_of_lt this hbb
    · exact hbb
  obtain ⟨hle, hbelow, hat⟩ := search_spec s.length (atOrAfter s next) mono
  have before : ∀ j (hj : j < s.length), Before next s[j] → j < searchNext s next := by
    intro j hj hjb
    apply Nat.lt_of_not_le
    intro hk
    have h1 := mono _ j hk hj (hat (by unfold searchNext at hk; omega))
    rw [atOrAfter_iff hj] at h1
    exact h1 hjb
  refine ⟨?_, ?_⟩
  · intro hnone a ha hab
    unfold lastBefore at hnone
    split at hnone
    · rename_i h0
      obtain ⟨j, hj, rfl⟩ := List.getElem_of_mem ha
      have := before j hj hab
      omega
    · simp at hnone
  · intro A hsome
    unfold lastBefore at hsome
    split at hsome
    · simp at hsome
    rename_i h0
    have hk : searchNext s next - 1 < s.length := by unfold searchNext at *; omega
    have hf := hbelow (searchNext s next - 1) (by unfold searchNext at *; omega)
    rw [← Bool.not_eq_true, atOrAfter_iff hk] at hf
    simp only [Option.some.injEq, List.getD_eq_getElem?_getD, List.getElem?_eq_getElem hk,
      Option.getD_some] at hsome
    subst hsome
    refine ⟨List.getElem_mem hk, Classical.not_not.1 hf, ?_⟩
    intro a ha hab
    obtain ⟨j, hj, rfl⟩ := List.getElem_of_mem ha
    have hjk := before j hj hab
    rcases Nat.lt_or_eq_of_le (Nat.le_sub_one_of_lt hjk) with hlt | heq
    · exact hsorted j _ hj hk hlt
    · simp [heq]

/-! ## Work and Wait -/

/-- Wait: from the last active time `a` to the next prompt; 0 when there is none (Go leaves it unset). -/
def waitOf (next : Option Int) (a : Int) : Int :=
  match next with
  | some n => n - a
  | none => 0

/-- Work and Wait for a prompt at `p` whose next later prompt is `next`:

```go
j := sort.Search(len(agent), func(k int) bool { return agent[k] >= next }) - 1
if j < 0 || agent[j] <= p {
	continue
}
out[i].Work = Round(agent[j]-p, 0)
if !math.IsInf(next, 1) {
	out[i].Wait = Round(next-agent[j], 0)
}
```
-/
def times1 (s : List Int) (p : Int) (next : Option Int) : Int × Int :=
  match lastBefore s next with
  | none => (0, 0)
  | some a => if a ≤ p then (0, 0) else (a - p, waitOf next a)

/-- `promptTimes`: Work and Wait for each prompt (0 where Go leaves them unset), given the times the
agent was active (`AgentTimes` and the end of each subagent). -/
def promptTimes (ps : List (Option Int)) (agent : List Int) : List (Int × Int) :=
  let s := sortI agent
  (ps.zip (loop ps).1).map fun (x, nx) =>
    match timeOf x with
    | some p => times1 s p nx
    | none => (0, 0)

/-- `A` is the last time the agent was active after the prompt at `p` and before `next`. -/
def IsLastActive (agent : List Int) (p : Int) (next : Option Int) (A : Int) : Prop :=
  A ∈ agent ∧ p < A ∧ Before next A ∧ ∀ a ∈ agent, p < a → Before next a → a ≤ A

theorem isLastActive_unique {agent : List Int} {p : Int} {next : Option Int} {A B : Int}
    (hA : IsLastActive agent p next A) (hB : IsLastActive agent p next B) : A = B := by
  have := hA.2.2.2 B hB.1 hB.2.1 hB.2.2.1
  have := hB.2.2.2 A hA.1 hA.2.1 hA.2.2.1
  omega

theorem times1_spec (agent : List Int) (p : Int) (next : Option Int) :
    (∀ A, IsLastActive agent p next A → times1 (sortI agent) p next = (A - p, waitOf next A)) ∧
    ((∀ a ∈ agent, p < a → ¬ Before next a) → times1 (sortI agent) p next = (0, 0)) := by
  have spec := lastBefore_spec (sorted_sortI agent) next
  unfold times1
  refine ⟨?_, ?_⟩
  · intro A hA
    obtain ⟨hAm, hpA, hAb, hAmax⟩ := hA
    cases hl : lastBefore (sortI agent) next with
    | none =>
      exact absurd hAb (spec.1 hl A (mem_sortI.2 hAm))
    | some a =>
      obtain ⟨ham, hab, hmax⟩ := spec.2 a hl
      have hAa := hmax A (mem_sortI.2 hAm) hAb
      have hle := hAmax a (mem_sortI.1 ham) (by omega) hab
      have : a = A := by omega
      subst this
      simp only [show ¬ (a ≤ p) by omega, ↓reduceIte]
  · intro hnone
    cases hl : lastBefore (sortI agent) next with
    | none => rfl
    | some a =>
      obtain ⟨ham, hab, _⟩ := spec.2 a hl
      simp only
      by_cases hap : a ≤ p
      · simp only [hap, ↓reduceIte]
      · exact absurd hab (hnone a (mem_sortI.1 ham) (by omega))

theorem promptTimes_get (ps : List (Option Int)) (agent : List Int) (i : Nat) (x : Option Int)
    (hx : ps[i]? = some x) :
    (promptTimes ps agent)[i]? = some (match timeOf x with
      | some p => times1 (sortI agent) p (firstGt p (ps.drop (i + 1)))
      | none => (0, 0)) := by
  have hn := nexts_correct ps i x hx
  unfold promptTimes
  have hz : (ps.zip (loop ps).1)[i]? = some (x, match timeOf x with
      | some p => firstGt p (ps.drop (i + 1))
      | none => none) := List.getElem?_zip_eq_some.2 ⟨hx, hn⟩
  rw [List.getElem?_map, hz]
  simp only [Option.map_some]
  split <;> simp_all

/-- When the agent was active after prompt `i` (at `p`) and before the next later prompt, Work runs to the
last such time `A`, and Wait from `A` to the next prompt. -/
theorem promptTimes_work (ps : List (Option Int)) (agent : List Int) (i : Nat) (p A : Int)
    (hx : ps[i]? = some (some p)) (hp : p ≠ 0)
    (hA : IsLastActive agent p (firstGt p (ps.drop (i + 1))) A) :
    (promptTimes ps agent)[i]? = some (A - p, waitOf (firstGt p (ps.drop (i + 1))) A) := by
  rw [promptTimes_get ps agent i _ hx]
  simp only [timeOf, hp, ↓reduceIte]
  rw [(times1_spec agent p _).1 A hA]

/-- When the agent wasn't active between prompt `i` and the next later prompt, Work and Wait are 0. -/
theorem promptTimes_idle (ps : List (Option Int)) (agent : List Int) (i : Nat) (p : Int)
    (hx : ps[i]? = some (some p)) (hp : p ≠ 0)
    (h : ∀ a ∈ agent, p < a → ¬ Before (firstGt p (ps.drop (i + 1))) a) :
    (promptTimes ps agent)[i]? = some (0, 0) := by
  rw [promptTimes_get ps agent i _ hx]
  simp only [timeOf, hp, ↓reduceIte]
  rw [(times1_spec agent p _).2 h]

/-- A prompt without a time (or at time 0) gets no Work or Wait. -/
theorem promptTimes_untimed (ps : List (Option Int)) (agent : List Int) (i : Nat) (x : Option Int)
    (hx : ps[i]? = some x) (h : timeOf x = none) : (promptTimes ps agent)[i]? = some (0, 0) := by
  rw [promptTimes_get ps agent i x hx, h]

/-- Work and Wait add up to the time from the prompt to the next later prompt. -/
theorem work_add_wait (p n A : Int) :
    (A - p) + waitOf (some n) A = n - p := by
  simp [waitOf]; omega

end Kiroku.PromptTimes
