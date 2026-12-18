/-!
# `compareVersions` (internal/cli/update.go)

A model of kiroku's `compareVersions`, and proofs that it orders every pair of strings
consistently: it is a total preorder on byte strings, and a total order on what it reads from them.

The model works on bytes, as Go's strings do, so it covers any input, not only valid tags.
`Vectors.lean` runs this model on chosen inputs and writes `testdata/proofs/compareversions.json`
(`lake exe vectors versions`),
which `TestCompareVersionsMatchesModel` compares with the Go code: if the Go code changes, that test
fails until this model (and its proofs) are updated to match.

kiroku calls `compareVersions` to decide whether a release is newer (`kiroku update`, `kiroku serve --check`)
and whether `kiroku update --to` would go back to an older version. What the proofs give those callers:

* `compareVersions_swap`: comparing `b` with `a` gives the opposite answer of comparing `a` with `b`,
  so "a is newer than b" and "b is older than a" never disagree.
* `compareVersions_refl`, `compareVersions_eq_trans`, `compareVersions_le_trans`,
  `compareVersions_lt_trans`: the answers are transitive, so sorting or picking the newest of several
  versions has one answer.
* `compareVersions_eq_iff`: two versions are "the same" exactly when they read as the same numbers and
  suffix. The examples at the end show what this means in practice.
-/

namespace Kiroku.Version

/-- A Go string: a sequence of bytes, not necessarily UTF-8. -/
abbrev Bytes := List UInt8

/-! ## Comparisons that are total orders -/

/-- `cmp` is a total order: it answers in the opposite way when the arguments are swapped, answers
`.eq` only for equal values, and is transitive. -/
structure IsOrder {α : Type} (cmp : α → α → Ordering) : Prop where
  swap : ∀ a b, cmp b a = (cmp a b).swap
  eq_iff : ∀ a b, cmp a b = .eq ↔ a = b
  lt_trans : ∀ a b c, cmp a b = .lt → cmp b c = .lt → cmp a c = .lt

theorem IsOrder.refl {α : Type} {cmp : α → α → Ordering} (h : IsOrder cmp) (a : α) : cmp a a = .eq :=
  (h.eq_iff a a).2 rfl

theorem IsOrder.gt_iff {α : Type} {cmp : α → α → Ordering} (h : IsOrder cmp) (a b : α) :
    cmp a b = .gt ↔ cmp b a = .lt := by
  rw [h.swap a b]; cases cmp a b <;> simp [Ordering.swap]

theorem IsOrder.le_trans {α : Type} {cmp : α → α → Ordering} (h : IsOrder cmp) (a b c : α)
    (hab : cmp a b ≠ .gt) (hbc : cmp b c ≠ .gt) : cmp a c ≠ .gt := by
  cases e1 : cmp a b
  · cases e2 : cmp b c
    · rw [h.lt_trans a b c e1 e2]; simp
    · rw [(h.eq_iff b c).1 e2] at e1; rw [e1]; simp
    · exact absurd e2 hbc
  · rw [(h.eq_iff a b).1 e1]; exact hbc
  · exact absurd e1 hab

/-- Natural numbers compared by value. -/
def cmpNat (a b : Nat) : Ordering :=
  if a < b then .lt else if b < a then .gt else .eq

theorem cmpNat_isOrder : IsOrder cmpNat where
  swap a b := by
    unfold cmpNat
    by_cases h1 : a < b <;> by_cases h2 : b < a <;> simp [h1, h2, Ordering.swap] <;> omega
  eq_iff a b := by
    unfold cmpNat
    by_cases h1 : a < b <;> by_cases h2 : b < a <;> simp [h1, h2] <;> omega
  lt_trans a b c := by
    unfold cmpNat
    by_cases h1 : a < b <;> by_cases h2 : b < a <;> by_cases h3 : b < c <;> by_cases h4 : c < b <;>
      by_cases h5 : a < c <;> simp [h1, h2, h3, h4, h5] <;> omega

/-- Bytes compared as unsigned numbers, as Go compares the bytes of strings. -/
def cmpByte (a b : UInt8) : Ordering := cmpNat a.toNat b.toNat

theorem cmpByte_isOrder : IsOrder cmpByte where
  swap a b := cmpNat_isOrder.swap _ _
  eq_iff a b := by
    unfold cmpByte
    rw [cmpNat_isOrder.eq_iff]
    exact UInt8.toNat_inj
  lt_trans a b c := cmpNat_isOrder.lt_trans _ _ _

/-- Lexicographic order of lists: the first difference decides, and a list comes before any longer
list it starts. -/
def cmpList {α : Type} (c : α → α → Ordering) : List α → List α → Ordering
  | [], [] => .eq
  | [], _ :: _ => .lt
  | _ :: _, [] => .gt
  | a :: as, b :: bs => (c a b).then (cmpList c as bs)

theorem then_eq_iff (x y : Ordering) : x.then y = .eq ↔ x = .eq ∧ y = .eq := by
  cases x <;> cases y <;> simp [Ordering.then]

theorem then_swap (x y : Ordering) : (x.then y).swap = x.swap.then y.swap := by
  cases x <;> cases y <;> rfl

theorem then_lt {x y : Ordering} : x.then y = .lt ↔ x = .lt ∨ (x = .eq ∧ y = .lt) := by
  cases x <;> cases y <;> simp [Ordering.then]

theorem cmpList_isOrder {α : Type} {c : α → α → Ordering} (hc : IsOrder c) : IsOrder (cmpList c) where
  swap a b := by
    induction a generalizing b with
    | nil => cases b <;> rfl
    | cons x xs ih =>
      cases b with
      | nil => rfl
      | cons y ys => simp only [cmpList, then_swap, ← ih ys, ← hc.swap x y]
  eq_iff a b := by
    induction a generalizing b with
    | nil => cases b <;> simp [cmpList]
    | cons x xs ih =>
      cases b with
      | nil => simp [cmpList]
      | cons y ys => simp [cmpList, ih ys, hc.eq_iff x y]
  lt_trans a b c := by
    induction a generalizing b c with
    | nil => cases b <;> cases c <;> simp [cmpList]
    | cons x xs ih =>
      cases b with
      | nil => simp [cmpList]
      | cons y ys =>
        cases c with
        | nil => simp [cmpList]
        | cons z zs =>
          simp only [cmpList, then_lt]
          intro h1 h2
          rcases h1 with h1 | ⟨h1, h1'⟩ <;> rcases h2 with h2 | ⟨h2, h2'⟩
          · exact .inl (hc.lt_trans x y z h1 h2)
          · rw [← (hc.eq_iff y z).1 h2]; exact .inl h1
          · rw [(hc.eq_iff x y).1 h1]; exact .inl h2
          · rw [(hc.eq_iff x y).1 h1, ← (hc.eq_iff y z).1 h2]
            exact .inr ⟨hc.refl y, ih ys zs h1' h2'⟩

/-- Pairs, compared by the first part and then by the second. -/
def cmpPair {α β : Type} (ca : α → α → Ordering) (cb : β → β → Ordering) (x y : α × β) : Ordering :=
  (ca x.1 y.1).then (cb x.2 y.2)

theorem cmpPair_isOrder {α β : Type} {ca : α → α → Ordering} {cb : β → β → Ordering}
    (ha : IsOrder ca) (hb : IsOrder cb) : IsOrder (cmpPair ca cb) where
  swap x y := by simp only [cmpPair, then_swap, ← ha.swap, ← hb.swap]
  eq_iff x y := by
    rcases x with ⟨x1, x2⟩; rcases y with ⟨y1, y2⟩
    simp [cmpPair, ha.eq_iff, hb.eq_iff]
  lt_trans x y z := by
    simp only [cmpPair, then_lt]
    intro h1 h2
    rcases h1 with h1 | ⟨h1, h1'⟩ <;> rcases h2 with h2 | ⟨h2, h2'⟩
    · exact .inl (ha.lt_trans _ _ _ h1 h2)
    · rw [← (ha.eq_iff _ _).1 h2]; exact .inl h1
    · rw [(ha.eq_iff _ _).1 h1]; exact .inl h2
    · rw [(ha.eq_iff _ _).1 h1, ← (ha.eq_iff _ _).1 h2]
      exact .inr ⟨ha.refl _, hb.lt_trans _ _ _ h1' h2'⟩

/-! ## What Go does -/

/-- `strings.Compare`: bytes compared one by one as unsigned numbers. -/
def stringsCompare : Bytes → Bytes → Ordering := cmpList cmpByte

/-- How `compareVersions` compares the suffixes (from the first `-` or `+`) of two versions with the
same numbers: equal suffixes are the same version, no suffix is newer than any suffix ("v1.0.0" is
newer than "v1.0.0-rc.1"), and otherwise `strings.Compare` decides.

```go
switch {
case pa == pb:
	return 0
case pa == "":
	return 1
case pb == "":
	return -1
}
return strings.Compare(pa, pb)
```
-/
def cmpSuffix (a b : Bytes) : Ordering :=
  if a = b then .eq else if a = [] then .gt else if b = [] then .lt else stringsCompare a b

theorem cmpSuffix_isOrder : IsOrder cmpSuffix where
  swap a b := by
    unfold cmpSuffix
    by_cases h : a = b
    · subst h; simp [Ordering.swap]
    · have h' : b ≠ a := fun e => h e.symm
      by_cases ha : a = [] <;> by_cases hb : b = [] <;>
        simp [h, h', ha, hb, Ordering.swap, (cmpList_isOrder cmpByte_isOrder).swap a b, stringsCompare]
  eq_iff a b := by
    unfold cmpSuffix
    by_cases h : a = b
    · simp [h]
    · by_cases ha : a = [] <;> by_cases hb : b = [] <;>
        simp [h, ha, hb, stringsCompare, (cmpList_isOrder cmpByte_isOrder).eq_iff a b]
  lt_trans a b c := by
    have hs := cmpList_isOrder cmpByte_isOrder
    unfold cmpSuffix
    by_cases hab : a = b
    · subst hab; simp
    by_cases hbc : b = c
    · subst hbc; simp [hab]
    by_cases hac : a = c
    · subst hac
      -- a < b and b < a cannot both hold
      by_cases ha : a = [] <;> by_cases hb : b = [] <;> simp [hab, hbc, ha, hb, stringsCompare]
      intro h1 h2
      rw [hs.swap] at h2; rw [h1] at h2; simp [Ordering.swap] at h2
    by_cases ha : a = [] <;> by_cases hb : b = [] <;> by_cases hc : c = [] <;>
      simp [hab, hbc, hac, ha, hb, hc, stringsCompare]
    · exact hs.lt_trans a b c

/-- A version as `compareVersions` reads it: the three numbers and the suffix. -/
abbrev Key := Nat × Nat × Nat × Bytes

/-- How `compareVersions` compares what it read: the numbers in order, then the suffix. -/
def cmpKey : Key → Key → Ordering :=
  cmpPair cmpNat (cmpPair cmpNat (cmpPair cmpNat cmpSuffix))

theorem cmpKey_isOrder : IsOrder cmpKey :=
  cmpPair_isOrder cmpNat_isOrder (cmpPair_isOrder cmpNat_isOrder (cmpPair_isOrder cmpNat_isOrder cmpSuffix_isOrder))

/-! ## Reading a version (`split` in `compareVersions`) -/

def byteV : UInt8 := 118      -- 'v'
def byteDot : UInt8 := 46     -- '.'
def byteMinus : UInt8 := 45   -- '-'
def bytePlus : UInt8 := 43    -- '+'

/-- `strings.TrimPrefix(v, "v")`: removes one leading `v`. -/
def trimV : Bytes → Bytes
  | b :: bs => if b = byteV then bs else b :: bs
  | [] => []

/-- `strings.IndexAny(v, "-+")` and the cut there: the part before the first `-` or `+`, and the rest. -/
def cutSuffix (v : Bytes) : Bytes × Bytes :=
  v.span (fun b => !(b == byteMinus || b == bytePlus))

/-- `strings.SplitN(v, ".", 3)`: at most three parts; the third keeps any further dots. -/
def splitN3 (v : Bytes) : List Bytes :=
  match v.span (· != byteDot) with
  | (a, []) => [a]
  | (a, _ :: r) =>
    match r.span (· != byteDot) with
    | (b, []) => [a, b]
    | (b, _ :: c) => [a, b, c]

def maxInt64 : Nat := 2 ^ 63 - 1
def maxUint64 : Nat := 2 ^ 64 - 1

/-- `strconv.Atoi` on 64-bit Go, for a part that has no sign (the parts never do: the cut at the first
`-` or `+` comes first). Reading stops at the first byte that is not a digit, with 0 (a syntax
error), unless the number has already passed the largest uint64, which gives the largest int64 (a
range error). A number that fits a uint64 but not an int64 also gives the largest int64. -/
def atoiFrom (n : Nat) : Bytes → Nat
  | [] => if n > maxInt64 then maxInt64 else n
  | b :: bs =>
    if 48 ≤ b.toNat ∧ b.toNat ≤ 57 then
      let n' := n * 10 + (b.toNat - 48)
      if n' > maxUint64 then maxInt64 else atoiFrom n' bs
    else 0

/-- `strconv.Atoi`, keeping the number even when it reports an error (`n[i], _ = strconv.Atoi(p)`):
the empty part reads as 0. -/
def atoi : Bytes → Nat
  | [] => 0
  | bs => atoiFrom 0 bs

/-- `split` in `compareVersions`: the three numbers (missing ones are 0) and the suffix. -/
def split (s : Bytes) : Key :=
  let (num, suffix) := cutSuffix (trimV s)
  let ns := (splitN3 num).map atoi
  (ns.getD 0 0, ns.getD 1 0, ns.getD 2 0, suffix)

/-- `compareVersions(a, b)`: `.lt` for -1, `.eq` for 0, `.gt` for 1. -/
def compareVersions (a b : Bytes) : Ordering := cmpKey (split a) (split b)

/-- The `int` Go returns. -/
def Ordering.toGo : Ordering → Int
  | .lt => -1
  | .eq => 0
  | .gt => 1

/-! ## What callers can rely on -/

theorem compareVersions_swap (a b : Bytes) :
    compareVersions b a = (compareVersions a b).swap :=
  cmpKey_isOrder.swap _ _

theorem compareVersions_refl (a : Bytes) : compareVersions a a = .eq :=
  cmpKey_isOrder.refl _

theorem compareVersions_eq_iff (a b : Bytes) : compareVersions a b = .eq ↔ split a = split b :=
  cmpKey_isOrder.eq_iff _ _

theorem compareVersions_eq_trans (a b c : Bytes) (hab : compareVersions a b = .eq)
    (hbc : compareVersions b c = .eq) : compareVersions a c = .eq := by
  rw [compareVersions_eq_iff] at *; exact hab.trans hbc

theorem compareVersions_lt_trans (a b c : Bytes) (hab : compareVersions a b = .lt)
    (hbc : compareVersions b c = .lt) : compareVersions a c = .lt :=
  cmpKey_isOrder.lt_trans _ _ _ hab hbc

theorem compareVersions_le_trans (a b c : Bytes) (hab : compareVersions a b ≠ .gt)
    (hbc : compareVersions b c ≠ .gt) : compareVersions a c ≠ .gt :=
  cmpKey_isOrder.le_trans _ _ _ hab hbc

/-- `kiroku update` treats a release as newer when `compareVersions(target, cur) > 0`, and as a
downgrade when it is `< 0`: these never both hold, and "newer" agrees with the current version being
older (`kiroku serve --check` asks `compareVersions(latest, cur) > 0`). -/
theorem newer_iff_older (target cur : Bytes) :
    compareVersions target cur = .gt ↔ compareVersions cur target = .lt :=
  cmpKey_isOrder.gt_iff _ _

/-! ## Examples: what "the same version" and "newer" mean -/

/-- The bytes of a string literal. -/
def b (s : String) : Bytes := s.toUTF8.toList

-- The leading `v` is optional.
example : compareVersions (b "1.2.3") (b "v1.2.3") = .eq := by decide +kernel
-- Missing numbers are 0.
example : compareVersions (b "v1.2") (b "v1.2.0") = .eq := by decide +kernel
-- Numbers compare by value, not as text.
example : compareVersions (b "v0.10.0") (b "v0.9.9") = .gt := by decide +kernel
-- A release is newer than its release candidates.
example : compareVersions (b "v1.0.0") (b "v1.0.0-rc.1") = .gt := by decide +kernel
-- Leading zeros are not significant: two different tags read as the same version.
example : compareVersions (b "v01.2.3") (b "v1.2.3") = .eq := by decide +kernel
-- Suffixes compare as text, not as SemVer does: rc.10 comes before rc.2.
example : compareVersions (b "v1.2.3-rc.10") (b "v1.2.3-rc.2") = .lt := by decide +kernel
-- A part that is not a number reads as 0.
example : compareVersions (b "v1.x.3") (b "v1.0.3") = .eq := by decide +kernel

end Kiroku.Version
