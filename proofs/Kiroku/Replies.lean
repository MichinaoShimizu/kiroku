/-!
# Which prompt a reply belongs to (`withReplies` in internal/core/session.go)

kiroku shows, under each prompt, the last thing the agent said in reply to it. The history doesn't say
which prompt a reply answers, so `withReplies` decides it from the times: a reply belongs to the latest
prompt at or before it, and a prompt keeps the latest of its replies. It does this with a stable sort and
a binary search (`sort.Search`), which is easy to get subtly wrong (ties, the first prompt, prompts
without a time), so this file models those steps as Go runs them and proves they give exactly the
answer the rule above describes, for every input:

* `owner_correct`: the binary search finds the latest prompt at or before the reply (among prompts with
  the same time, the last one in the session), and none when every prompt is later.
* `withReplies_some_iff`, `withReplies_none_iff`: a prompt shows the latest reply that belongs to it
  (among replies with the same time, the last one read), and no reply when none belongs to it.
* Consequences callers rely on: a reply is shown under at most one prompt, a prompt without a time never
  shows one (`no_time_no_reply`), and a reply from before the first prompt is dropped
  (`early_reply_dropped`).

Times are modelled as integers. Go compares `float64`s, which are totally ordered as long as there is no
NaN; kiroku never lets one in (`core.ParseTS` and `core.Num` refuse NaN and infinities).
`Vectors.lean` writes `testdata/proofs/replies.json`, and `TestWithRepliesMatchesModel` checks the Go
code against it.
-/

namespace Kiroku.Replies

/-! ## Order by (time, position) -/

/-- `a` comes before `b` by time, and by position in the session when the times are equal. -/
def LexLt (a b : Int × Nat) : Prop := a.1 < b.1 ∨ (a.1 = b.1 ∧ a.2 < b.2)

/-- `a` is `b` or comes before it. -/
def LexLe (a b : Int × Nat) : Prop := a = b ∨ LexLt a b

theorem LexLt.trans {a b c : Int × Nat} (h1 : LexLt a b) (h2 : LexLt b c) : LexLt a c := by
  unfold LexLt at *; omega

theorem LexLt.irrefl (a : Int × Nat) : ¬ LexLt a a := by
  unfold LexLt; omega

theorem LexLt.time_le {a b : Int × Nat} (h : LexLt a b) : a.1 ≤ b.1 := by
  unfold LexLt at h; omega

theorem lexLt_of {a b : Int × Nat} (h1 : a.1 ≤ b.1) (h2 : a.2 < b.2) : LexLt a b := by
  unfold LexLt; omega

theorem LexLe.antisymm {a b : Int × Nat} (h1 : LexLe a b) (h2 : LexLe b a) : a = b := by
  rcases h1 with h1 | h1
  · exact h1
  rcases h2 with h2 | h2
  · exact h2.symm
  exact absurd (h1.trans h2) (LexLt.irrefl a)

theorem LexLe.of_lt_or_eq {a b : Int × Nat} (h : LexLt a b ∨ a = b) : LexLe a b := by
  rcases h with h | h
  · exact .inr h
  · exact .inl h

/-! ## The stable sort (`sort.SliceStable` by time) -/

/-- Puts `x` before the first element that is not earlier than it. -/
def insertT (x : Int × Nat) : List (Int × Nat) → List (Int × Nat)
  | [] => [x]
  | y :: ys => if x.1 ≤ y.1 then x :: y :: ys else y :: insertT x ys

/-- A stable sort by time (insertion sort). A stable sort's result is unique: elements in order of
time, and of their original order for equal times. So this gives what `sort.SliceStable` gives. -/
def sortT : List (Int × Nat) → List (Int × Nat)
  | [] => []
  | x :: xs => insertT x (sortT xs)

theorem mem_insertT {x y : Int × Nat} {l : List (Int × Nat)} : y ∈ insertT x l ↔ y = x ∨ y ∈ l := by
  induction l with
  | nil => simp [insertT]
  | cons z zs ih =>
    unfold insertT
    split
    · simp
    · simp only [List.mem_cons, ih, or_left_comm]

theorem mem_sortT {y : Int × Nat} {l : List (Int × Nat)} : y ∈ sortT l ↔ y ∈ l := by
  induction l with
  | nil => simp [sortT]
  | cons x xs ih => simp [sortT, mem_insertT, ih]

theorem sorted_insertT {x : Int × Nat} {l : List (Int × Nat)} (hl : l.Pairwise LexLt)
    (hx : ∀ y ∈ l, x.2 < y.2) : (insertT x l).Pairwise LexLt := by
  induction l with
  | nil => simp [insertT]
  | cons y ys ih =>
    rw [List.pairwise_cons] at hl
    unfold insertT
    split
    · rename_i hxy
      refine List.pairwise_cons.2 ⟨?_, List.pairwise_cons.2 hl⟩
      intro z hz
      rcases List.mem_cons.1 hz with rfl | hz
      · exact lexLt_of hxy (hx _ (List.mem_cons_self ..))
      · exact lexLt_of (Int.le_trans hxy (hl.1 z hz).time_le) (hx z (List.mem_cons_of_mem _ hz))
    · rename_i hxy
      refine List.pairwise_cons.2 ⟨?_, ih hl.2 (fun z hz => hx z (List.mem_cons_of_mem _ hz))⟩
      intro z hz
      rcases mem_insertT.1 hz with rfl | hz
      · left; omega
      · exact hl.1 z hz

/-- Sorting elements whose positions increase gives a list ordered strictly by (time, position). -/
theorem sorted_sortT {l : List (Int × Nat)} (h : l.Pairwise (fun a b => a.2 < b.2)) :
    (sortT l).Pairwise LexLt := by
  induction l with
  | nil => simp [sortT]
  | cons x xs ih =>
    rw [List.pairwise_cons] at h
    exact sorted_insertT (ih h.2) (fun y hy => h.1 y (mem_sortT.1 hy))

theorem zipIdx_pairwise {α : Type} (l : List α) (n : Nat) :
    (l.zipIdx n).Pairwise (fun a b => a.2 < b.2) := by
  induction l generalizing n with
  | nil => simp
  | cons x xs ih =>
    rw [List.zipIdx_cons, List.pairwise_cons]
    refine ⟨?_, ih (n + 1)⟩
    intro y hy
    have := List.mem_zipIdx (x := y.1) (i := y.2) hy
    simp only at this ⊢; omega

/-! ## `sort.Search` -/

/-- `sort.Search(n, f)` as Go writes it: a binary search for the first index where `f` is true. -/
def searchGo (f : Nat → Bool) (i j : Nat) : Nat :=
  if i < j then
    if f ((i + j) / 2) then searchGo f i ((i + j) / 2) else searchGo f ((i + j) / 2 + 1) j
  else i
termination_by j - i

def search (n : Nat) (f : Nat → Bool) : Nat := searchGo f 0 n

/-- For an `f` that stays true once it is true (on `0 ≤ k < n`), `sort.Search` returns the first index
where `f` is true, or `n`. -/
theorem search_spec (n : Nat) (f : Nat → Bool)
    (mono : ∀ a b, a ≤ b → b < n → f a = true → f b = true) :
    search n f ≤ n ∧ (∀ k, k < search n f → f k = false) ∧ (search n f < n → f (search n f) = true) := by
  suffices h : ∀ i j, i ≤ j → j ≤ n → (∀ k, k < i → f k = false) → (j < n → f j = true) →
      i ≤ searchGo f i j ∧ searchGo f i j ≤ j ∧ (∀ k, k < searchGo f i j → f k = false) ∧
        (searchGo f i j < n → f (searchGo f i j) = true) by
    have := h 0 n (Nat.zero_le _) (Nat.le_refl _) (fun k hk => absurd hk (Nat.not_lt_zero _))
      (fun h => absurd h (Nat.lt_irrefl _))
    exact ⟨this.2.1, this.2.2.1, this.2.2.2⟩
  intro i j
  induction i, j using searchGo.induct f with
  | case1 i j hij hm ih =>
    intro _ hj hlo hhi
    rw [searchGo]; simp only [hij, hm, ↓reduceIte]
    have := ih (by omega) (by omega) hlo (fun _ => hm)
    exact ⟨this.1, by omega, this.2.2⟩
  | case2 i j hij hm ih =>
    intro _ hj hlo hhi
    rw [searchGo]; simp only [hij, hm, Bool.false_eq_true, ↓reduceIte]
    have hlo' : ∀ k, k < (i + j) / 2 + 1 → f k = false := by
      intro k hk
      cases hfk : f k
      · rfl
      · exact absurd (mono k ((i + j) / 2) (by omega) (by omega) hfk) hm
    have := ih (by omega) hj hlo' hhi
    exact ⟨by have := this.1; omega, this.2.1, this.2.2⟩
  | case3 i j hij =>
    intro hle _ hlo hhi
    rw [searchGo]; simp only [hij, ↓reduceIte]
    have : i = j := by omega
    subst this
    exact ⟨Nat.le_refl _, Nat.le_refl _, hlo, hhi⟩

/-! ## Finding the prompt a reply belongs to -/

/-- `slots` in `withReplies`: (time, position) of each prompt that has a time (Go skips `nil` and 0). -/
def slot (pi : Option Int × Nat) : Option (Int × Nat) :=
  match pi.1 with
  | some t => if t = 0 then none else some (t, pi.2)
  | none => none

def slotsOf (ps : List (Option Int)) : List (Int × Nat) := ps.zipIdx.filterMap slot

theorem slot_eq {pi : Option Int × Nat} {x : Int × Nat} :
    slot pi = some x ↔ pi.1 = some x.1 ∧ x.1 ≠ 0 ∧ pi.2 = x.2 := by
  rcases pi with ⟨p, j⟩; rcases x with ⟨t, i⟩
  cases p with
  | none => simp [slot]
  | some t' =>
    by_cases ht : t' = 0
    · simp [slot, ht]; omega
    · simp [slot, ht]; omega

/-- Prompt `i` has time `t` (not missing, not 0). -/
def Timed (ps : List (Option Int)) (i : Nat) (t : Int) : Prop := ps[i]? = some (some t) ∧ t ≠ 0

theorem mem_slotsOf {ps : List (Option Int)} {t : Int} {i : Nat} :
    (t, i) ∈ slotsOf ps ↔ Timed ps i t := by
  unfold slotsOf Timed
  rw [List.mem_filterMap]
  constructor
  · rintro ⟨⟨p, j⟩, hmem, hf⟩
    rw [List.mem_zipIdx_iff_getElem?] at hmem
    obtain ⟨h1, h2, h3⟩ := slot_eq.1 hf
    simp only at h1 h2 h3 hmem
    subst h1; subst h3
    exact ⟨hmem, h2⟩
  · rintro ⟨h, ht⟩
    exact ⟨(some t, i), List.mem_zipIdx_iff_getElem?.2 h, slot_eq.2 ⟨rfl, ht, rfl⟩⟩

theorem slotsOf_pairwise (ps : List (Option Int)) : (slotsOf ps).Pairwise (fun a b => a.2 < b.2) := by
  unfold slotsOf
  rw [List.pairwise_filterMap]
  refine (zipIdx_pairwise ps 0).imp ?_
  intro a b hab x hx y hy
  rw [← (slot_eq.1 hx).2.2, ← (slot_eq.1 hy).2.2]
  exact hab

/-- `slots[k].t > r` -/
def above (slots : List (Int × Nat)) (r : Int) (k : Nat) : Bool := decide (r < (slots.getD k (0, 0)).1)

/-- `sort.Search(len(slots), func(k int) bool { return slots[k].t > r })` -/
def searchKey (slots : List (Int × Nat)) (r : Int) : Nat := search slots.length (above slots r)

theorem above_iff {s : List (Int × Nat)} {r : Int} {k : Nat} (hk : k < s.length) :
    above s r k = true ↔ r < s[k].1 := by
  simp [above, List.getD_eq_getElem?_getD, List.getElem?_eq_getElem hk]

/-- The prompt `withReplies` picks for a reply at time `r`, given the sorted `slots`:
`j := sort.Search(len(slots), func(k) { return slots[k].t > r }) - 1`, none when `j < 0`. -/
def ownerAlg (slots : List (Int × Nat)) (r : Int) : Option Nat :=
  if searchKey slots r = 0 then none else some (slots.getD (searchKey slots r - 1) (0, 0)).2

/-- What `ownerAlg` finds in a list ordered by (time, position): the last element at or before `r`. -/
theorem ownerAlg_spec {s : List (Int × Nat)} (hs : s.Pairwise LexLt) (r : Int) :
    (ownerAlg s r = none → ∀ y ∈ s, r < y.1) ∧
    (∀ i, ownerAlg s r = some i →
      ∃ t, (t, i) ∈ s ∧ t ≤ r ∧ ∀ y ∈ s, y.1 ≤ r → LexLe y (t, i)) := by
  have hsorted := List.pairwise_iff_getElem.1 hs
  have mono : ∀ a b, a ≤ b → b < s.length → above s r a = true → above s r b = true := by
    intro a b hab hb ha
    rw [above_iff (by omega)] at ha
    rw [above_iff hb]
    rcases Nat.lt_or_eq_of_le hab with hab | rfl
    · exact Int.lt_of_lt_of_le ha (hsorted a b (by omega) hb hab).time_le
    · exact ha
  obtain ⟨hle, hbelow, hat⟩ := search_spec s.length (above s r) mono
  -- every element at or before r is before position `searchKey`
  have before : ∀ j (hj : j < s.length), s[j].1 ≤ r → j < searchKey s r := by
    intro j hj hjr
    apply Nat.lt_of_not_le
    intro hk
    have h1 := mono _ j hk hj (hat (by unfold searchKey at hk; omega))
    rw [above_iff hj] at h1
    omega
  refine ⟨?_, ?_⟩
  · intro hnone y hy
    unfold ownerAlg at hnone
    split at hnone
    · rename_i h0
      obtain ⟨j, hj, rfl⟩ := List.getElem_of_mem hy
      by_cases hjr : s[j].1 ≤ r
      · have := before j hj hjr; omega
      · omega
    · simp at hnone
  · intro i hsome
    unfold ownerAlg at hsome
    split at hsome
    · simp at hsome
    rename_i h0
    have hk : searchKey s r - 1 < s.length := by unfold searchKey at *; omega
    have hf := hbelow (searchKey s r - 1) (by unfold searchKey at *; omega)
    rw [← Bool.not_eq_true, above_iff hk] at hf
    simp only [Option.some.injEq, List.getD_eq_getElem?_getD, List.getElem?_eq_getElem hk,
      Option.getD_some] at hsome
    subst hsome
    refine ⟨s[searchKey s r - 1].1, List.getElem_mem hk, by omega, ?_⟩
    intro y hy hyr
    obtain ⟨j, hj, rfl⟩ := List.getElem_of_mem hy
    have hjk := before j hj hyr
    rcases Nat.lt_or_eq_of_le (Nat.le_sub_one_of_lt hjk) with hlt | heq
    · exact .inr (hsorted j _ hj hk hlt)
    · exact .inl (by simp [heq])

/-- Reply time `r` belongs to prompt `i`: prompt `i` has a time at or before `r`, and no prompt that comes
later in (time, position) order does. -/
def IsOwner (ps : List (Option Int)) (r : Int) (i : Nat) : Prop :=
  ∃ t, Timed ps i t ∧ t ≤ r ∧ ∀ i' t', Timed ps i' t' → t' ≤ r → LexLe (t', i') (t, i)

/-- The binary search over the sorted prompts finds exactly the owner. -/
theorem owner_correct (ps : List (Option Int)) (r : Int) (i : Nat) :
    ownerAlg (sortT (slotsOf ps)) r = some i ↔ IsOwner ps r i := by
  have hs := sorted_sortT (slotsOf_pairwise ps)
  have spec := ownerAlg_spec hs r
  constructor
  · intro h
    obtain ⟨t, hmem, htr, hmax⟩ := spec.2 i h
    refine ⟨t, mem_slotsOf.1 (mem_sortT.1 hmem), htr, ?_⟩
    intro i' t' ht' ht'r
    exact hmax (t', i') (mem_sortT.2 (mem_slotsOf.2 ht')) ht'r
  · rintro ⟨t, ht, htr, hmax⟩
    cases hown : ownerAlg (sortT (slotsOf ps)) r with
    | none =>
      have := spec.1 hown (t, i) (mem_sortT.2 (mem_slotsOf.2 ht))
      simp only at this; omega
    | some i' =>
      obtain ⟨t', hmem', ht'r, hmax'⟩ := spec.2 i' hown
      have h1 := hmax i' t' (mem_slotsOf.1 (mem_sortT.1 hmem')) ht'r
      have h2 := hmax' (t, i) (mem_sortT.2 (mem_slotsOf.2 ht)) htr
      have := LexLe.antisymm h1 h2
      simp only [Prod.mk.injEq] at this
      rw [this.2]

/-! ## Giving each prompt its last reply -/

/-- `withReplies(ps)` with replies at times `rs` (in the order read): for each prompt, the position in
`rs` of the reply it shows, if any.

```go
for _, r := range rs { // sorted stably by time
	j := sort.Search(len(slots), func(k int) bool { return slots[k].t > *r.t }) - 1
	if j < 0 {
		continue
	}
	out[slots[j].i].Reply = &rep
}
```
Go returns early when there are no replies or no prompts with a time; that gives the same answer. -/
def withReplies (ps : List (Option Int)) (rs : List Int) : List (Option Nat) :=
  let slots := sortT (slotsOf ps)
  (sortT rs.zipIdx).foldl
    (fun out r =>
      match ownerAlg slots r.1 with
      | some i => out.set i (some r.2)
      | none => out)
    (ps.map fun _ => none)

/-- The last element of `l` for which `p` holds. -/
def lastOf {α : Type} (p : α → Bool) : List α → Option α
  | [] => none
  | x :: xs => (lastOf p xs).or (if p x then some x else none)

theorem lastOf_some {p : Int × Nat → Bool} {l : List (Int × Nat)} (hl : l.Pairwise LexLt)
    {x : Int × Nat} (h : lastOf p l = some x) : x ∈ l ∧ p x ∧ ∀ y ∈ l, p y → LexLe y x := by
  induction l with
  | nil => simp [lastOf] at h
  | cons z zs ih =>
    rw [List.pairwise_cons] at hl
    simp only [lastOf] at h
    cases hrest : lastOf p zs with
    | some w =>
      rw [hrest] at h
      simp only [Option.some_or, Option.some.injEq] at h
      subst h
      obtain ⟨hm, hp, hmax⟩ := ih hl.2 hrest
      refine ⟨List.mem_cons_of_mem _ hm, hp, ?_⟩
      intro y hy hpy
      rcases List.mem_cons.1 hy with rfl | hy
      · exact .inr (hl.1 _ hm)
      · exact hmax y hy hpy
    | none =>
      rw [hrest] at h
      simp only [Option.none_or] at h
      split at h
      · simp only [Option.some.injEq] at h
        subst h
        refine ⟨List.mem_cons_self .., by assumption, ?_⟩
        intro y hy hpy
        rcases List.mem_cons.1 hy with rfl | hy
        · exact .inl rfl
        · induction zs with
          | nil => simp at hy
          | cons a as _ =>
            exfalso
            -- an element of zs with p would make lastOf p zs some
            have : ∀ l : List (Int × Nat), lastOf p l = none → ∀ y ∈ l, p y = false := by
              intro l
              induction l with
              | nil => simp
              | cons b bs ihb =>
                intro hb y hy
                simp only [lastOf] at hb
                cases hbs : lastOf p bs with
                | some _ => rw [hbs] at hb; simp at hb
                | none =>
                  rw [hbs] at hb
                  simp only [Option.none_or] at hb
                  rcases List.mem_cons.1 hy with rfl | hy
                  · split at hb <;> simp_all
                  · exact ihb hbs y hy
            have := this _ hrest y hy
            simp_all
      · simp at h

theorem lastOf_none {α : Type} {p : α → Bool} {l : List α} (h : lastOf p l = none) :
    ∀ y ∈ l, p y = false := by
  induction l with
  | nil => simp
  | cons b bs ih =>
    intro y hy
    simp only [lastOf] at h
    cases hbs : lastOf p bs with
    | some _ => rw [hbs] at h; simp at h
    | none =>
      rw [hbs] at h
      simp only [Option.none_or] at h
      rcases List.mem_cons.1 hy with rfl | hy
      · split at h <;> simp_all
      · exact ih hbs y hy

/-- What the loop leaves in each prompt: the last reply (in the loop's order) whose owner it is. -/
theorem foldl_replies (slots : List (Int × Nat)) (L : List (Int × Nat)) (out : List (Option Nat))
    (i : Nat) (hi : i < out.length) :
    (L.foldl (fun out r =>
        match ownerAlg slots r.1 with
        | some i => out.set i (some r.2)
        | none => out) out)[i]? =
      match lastOf (fun r => ownerAlg slots r.1 == some i) L with
      | some r => some (some r.2)
      | none => out[i]? := by
  induction L generalizing out with
  | nil => simp [lastOf]
  | cons x xs ih =>
    simp only [List.foldl_cons]
    have hlen : i < (match ownerAlg slots x.1 with
        | some i => out.set i (some x.2)
        | none => out).length := by
      split <;> simp [hi]
    rw [ih _ hlen]
    simp only [lastOf]
    cases lastOf (fun r => ownerAlg slots r.1 == some i) xs with
    | some r => simp
    | none =>
      simp only [Option.none_or]
      split
      · rename_i j hx
        simp only [hx, beq_iff_eq, Option.some.injEq]
        by_cases hij : j = i
        · subst hij; simp [hi]
        · simp [hij]
      · rename_i hx
        simp [hx]

/-- A prompt shows the reply at position `k` exactly when that reply belongs to it and every other
reply that belongs to it comes before it in (time, position) order. -/
theorem withReplies_some_iff (ps : List (Option Int)) (rs : List Int) (i k : Nat) (hi : i < ps.length) :
    (withReplies ps rs)[i]? = some (some k) ↔
      ∃ r, rs[k]? = some r ∧ IsOwner ps r i ∧
        ∀ (k' : Nat) (r' : Int), rs[k']? = some r' → IsOwner ps r' i → LexLe (r', k') (r, k) := by
  have hsorted := sorted_sortT (zipIdx_pairwise rs 0)
  unfold withReplies
  rw [foldl_replies _ _ _ i (by simp [hi])]
  constructor
  · intro h
    split at h
    · rename_i x hx
      simp only [Option.some.injEq] at h
      obtain ⟨hm, hp, hmax⟩ := lastOf_some hsorted hx
      have hmz := mem_sortT.1 hm
      refine ⟨x.1, ?_, ?_, ?_⟩
      · rw [← h]; exact List.mem_zipIdx_iff_getElem?.1 hmz
      · exact (owner_correct ps x.1 i).1 (by simpa using hp)
      · intro k' r' hk' hown
        have := hmax (r', k') (mem_sortT.2 (List.mem_zipIdx_iff_getElem?.2 hk'))
          (by simpa using (owner_correct ps r' i).2 hown)
        rw [← h]; exact this
    · simp [hi] at h
  · rintro ⟨r, hr, hown, hmax⟩
    split
    · rename_i x hx
      obtain ⟨hm, hp, hmax'⟩ := lastOf_some hsorted hx
      have hmz := List.mem_zipIdx_iff_getElem?.1 (mem_sortT.1 hm)
      have h1 := hmax x.2 x.1 hmz ((owner_correct ps x.1 i).1 (by simpa using hp))
      have h2 := hmax' (r, k) (mem_sortT.2 (List.mem_zipIdx_iff_getElem?.2 hr))
        (by simpa using (owner_correct ps r i).2 hown)
      have := LexLe.antisymm h1 h2
      simp only [Prod.mk.injEq] at this
      rw [this.2]
    · rename_i hx
      have := lastOf_none hx (r, k) (mem_sortT.2 (List.mem_zipIdx_iff_getElem?.2 hr))
      simp only [beq_eq_false_iff_ne, ne_eq] at this
      exact absurd ((owner_correct ps r i).2 hown) this

/-- A prompt shows no reply exactly when no reply belongs to it. -/
theorem withReplies_none_iff (ps : List (Option Int)) (rs : List Int) (i : Nat) (hi : i < ps.length) :
    (withReplies ps rs)[i]? = some none ↔ ∀ (k : Nat) (r : Int), rs[k]? = some r → ¬ IsOwner ps r i := by
  have hsorted := sorted_sortT (zipIdx_pairwise rs 0)
  unfold withReplies
  rw [foldl_replies _ _ _ i (by simp [hi])]
  constructor
  · intro h k r hr hown
    split at h
    · simp at h
    · rename_i hx
      have := lastOf_none hx (r, k) (mem_sortT.2 (List.mem_zipIdx_iff_getElem?.2 hr))
      simp only [beq_eq_false_iff_ne, ne_eq] at this
      exact this ((owner_correct ps r i).2 hown)
  · intro h
    split
    · rename_i x hx
      obtain ⟨hm, hp, _⟩ := lastOf_some hsorted hx
      exact absurd ((owner_correct ps x.1 i).1 (by simpa using hp))
        (h x.2 x.1 (List.mem_zipIdx_iff_getElem?.1 (mem_sortT.1 hm)))
    · simp [hi]

theorem length_withReplies (ps : List (Option Int)) (rs : List Int) :
    (withReplies ps rs).length = ps.length := by
  unfold withReplies
  suffices ∀ (L : List (Int × Nat)) (out : List (Option Nat)), (L.foldl (fun out r =>
      match ownerAlg (sortT (slotsOf ps)) r.1 with
      | some i => out.set i (some r.2)
      | none => out) out).length = out.length by simp [this]
  intro L
  induction L with
  | nil => simp
  | cons x xs ih => intro out; simp only [List.foldl_cons, ih]; split <;> simp

/-! ## What callers rely on -/

/-- A reply has at most one owner, so it is shown under at most one prompt. -/
theorem owner_unique {ps : List (Option Int)} {r : Int} {i j : Nat}
    (hi : IsOwner ps r i) (hj : IsOwner ps r j) : i = j := by
  have := ((owner_correct ps r i).2 hi).symm.trans ((owner_correct ps r j).2 hj)
  simpa using this

/-- A prompt without a time (or with time 0) never shows a reply. -/
theorem no_time_no_reply (ps : List (Option Int)) (rs : List Int) (i : Nat) (hi : i < ps.length)
    (h : ∀ t, ¬ Timed ps i t) : (withReplies ps rs)[i]? = some none :=
  (withReplies_none_iff ps rs i hi).2 fun _ _ _ ⟨t, ht, _⟩ => h t ht

/-- A reply from before every prompt is shown under none of them. -/
theorem early_reply_dropped (ps : List (Option Int)) (r : Int)
    (h : ∀ i t, Timed ps i t → r < t) (i : Nat) : ¬ IsOwner ps r i :=
  fun ⟨t, ht, htr, _⟩ => by have := h i t ht; omega

end Kiroku.Replies
