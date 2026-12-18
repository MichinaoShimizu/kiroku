import Kiroku.Version
import Kiroku.Replies
import Kiroku.Segments
import Kiroku.PromptTimes

/-!
Writes the test data the Go tests compare the code with: what each model answers on chosen inputs.

    cd proofs
    lake exe vectors versions > ../testdata/proofs/compareversions.json  # TestCompareVersionsMatchesModel
    lake exe vectors replies > ../testdata/proofs/replies.json           # TestWithRepliesMatchesModel
    lake exe vectors segments > ../testdata/proofs/segments.json         # TestSegmentsMatchesModel
    lake exe vectors prompttimes > ../testdata/proofs/prompttimes.json   # TestPromptTimesMatchesModel

The inputs are fixed (a fixed pseudo-random sequence), so the files only change when a model does.
-/

/-! ## compareVersions -/

namespace VersionVectors
open Kiroku.Version

/-- Inputs chosen to reach every branch of `compareVersions` and `strconv.Atoi`. -/
def inputs : List Bytes :=
  ([ "", "v", "vv", "V1.2.3", "v1.2.3", "1.2.3", "v01.2.3", "v1.2", "v1", "v1.2.3.4", "v1..3",
     "v1.2.x", "v1.2.3x", " v1.2.3", "v0.0.0", "v0.9.9", "v0.10.0", "v1.10.0", "v2.0.0",
     "v1.2.3-", "v1.2.3-rc.1", "v1.2.3-rc.2", "v1.2.3-rc.10", "v1.2.3-a", "v1.2.3-ab", "v1.2.3-b",
     "v1.2.3+build", "v1.2.3-+", "v-1.2.3", "v1.-2.3", "v+1.2.3", "v1.2.3-é",
     -- strconv.Atoi: 18 digits take the fast path; longer ones go through ParseInt.
     "v999999999999999999.0.0", "v9223372036854775807.0.0", "v9223372036854775808.0.0",
     "v18446744073709551615.0.0", "v18446744073709551615x.0.0", "v18446744073709551616x.0.0",
     "v99999999999999999999.0.0" ].map b)
  ++ [[0xff], [118, 49, 46, 50, 46, 51, 45, 0xff], [118, 49, 46, 50, 46, 51, 45, 0x7f]]

def hexDigit (n : Nat) : Char := "0123456789abcdef".toList.getD n '0'

/-- Hex, so that bytes that are not UTF-8 survive JSON. -/
def hex (bs : Bytes) : String :=
  String.join (bs.map fun x => String.ofList [hexDigit (x.toNat / 16), hexDigit (x.toNat % 16)])

/-- Every pair of the inputs. -/
def rows : List String :=
  inputs.flatMap fun a => inputs.map fun c =>
    s!"\{\"a\":\"{hex a}\",\"b\":\"{hex c}\",\"want\":{(compareVersions a c).toGo}}"

end VersionVectors

/-! ## A fixed pseudo-random sequence -/

/-- A linear congruential generator (the constants of glibc's `rand`), so the inputs never change. -/
def next (s : Nat) : Nat := (s * 1103515245 + 12345) % 2147483648

/-- `count` numbers below `bound`, and the state after them. -/
def draws (s : Nat) (count bound : Nat) : List Nat × Nat :=
  match count with
  | 0 => ([], s)
  | c + 1 =>
    let s' := next s
    let (rest, s'') := draws s' c bound
    ((s' / 65536) % bound :: rest, s'')

def jsonInt (i : Int) : String := toString i

def jsonList (xs : List String) : String := "[" ++ ",".intercalate xs ++ "]"

/-! ## withReplies -/

namespace ReplyVectors
open Kiroku.Replies

/-- A prompt's time: missing (`nil`), 0 (which Go also skips), or 1 to 6 (so that times often tie). -/
def promptTime (k : Nat) : Option Int :=
  if k = 0 then none else some (Int.ofNat (k - 1))

/-- `count` cases with `min` to `min + spread - 1` prompts and replies, at times 0 to 7 (so that
times often tie). Go's `sort.Slice` happens to be stable up to 12 elements, so only cases with more
than 12 prompts or replies show that the sort must be stable. -/
def cases (count min spread seed : Nat) : List String :=
  (go count seed).1
where
  go : Nat → Nat → List String × Nat
    | 0, s => ([], s)
    | c + 1, s =>
      let (sizes, s1) := draws s 2 spread
      let (pk, s2) := draws s1 (min + sizes.getD 0 0) 8
      let (rk, s3) := draws s2 (min + sizes.getD 1 0) 8
      let ps := pk.map promptTime
      let rs := rk.map Int.ofNat
      let want := withReplies ps rs
      let row := "{\"prompts\":" ++ jsonList (ps.map fun p => match p with | some t => jsonInt t | none => "null") ++
        ",\"replies\":" ++ jsonList (rs.map jsonInt) ++
        ",\"want\":" ++ jsonList (want.map fun w => match w with | some k => toString k | none => "null") ++ "}"
      let (rest, s4) := go c s3
      (row :: rest, s4)

end ReplyVectors

/-! ## Segments -/

namespace SegmentVectors
open Kiroku.Segments

def gaps : List Int := [0, 60, 300, 1800]

/-- Steps between events: the edges of each gap (one second under, on, over), and anything up to 40
minutes. -/
def step (k : Nat) (r : Nat) : Int :=
  match [0, 1, 59, 60, 61, 299, 300, 301, 1799, 1800, 1801][k]? with
  | some d => d
  | none => Int.ofNat r

/-- `count` cases of 1 to 8 times in order (as `Finish` passes them), each with every gap above. -/
def cases (count : Nat) : List String :=
  (go count 1218).1
where
  go : Nat → Nat → List String × Nat
    | 0, s => ([], s)
    | c + 1, s =>
      let (size, s1) := draws s 1 8
      let (kinds, s2) := draws s1 (size.getD 0 0) 14
      let (rand, s2) := draws s2 (size.getD 0 0) 2401
      let steps := (kinds.zip rand).map fun (k, r) => step k r
      let start : Int := 1765000000
      let ts := steps.foldl (fun acc d => acc ++ [acc.getLastD start + d]) []
      let rows := gaps.map fun gap =>
        let bands := segments gap start ts
        "{\"times\":" ++ jsonList ((start :: ts).map jsonInt) ++ ",\"gap\":" ++ jsonInt gap ++
          ",\"want\":" ++ jsonList (bands.map fun b => jsonList [jsonInt b.1, jsonInt b.2.1, toString b.2.2]) ++ "}"
      let (rest, s3) := go c s2
      (rows ++ rest, s3)

end SegmentVectors

/-! ## promptTimes -/

namespace PromptTimeVectors
open Kiroku.PromptTimes

/-- A prompt's time: missing (`nil`), 0 (which Go also skips), or 1 to 9. -/
def promptTime (k : Nat) : Option Int :=
  if k = 0 then none else some (Int.ofNat (k - 1))

/-- `count` cases with `min` to `min + spread - 1` prompts and active times (1 to 10). The larger cases
make the stack in `promptTimes` grow and shrink many times. -/
def cases (count min spread seed : Nat) : List String :=
  (go count seed).1
where
  go : Nat → Nat → List String × Nat
    | 0, s => ([], s)
    | c + 1, s =>
      let (sizes, s1) := draws s 2 spread
      let (pk, s2) := draws s1 (min + sizes.getD 0 0) 11
      let (ak, s3) := draws s2 (min + sizes.getD 1 0) 10
      let ps := pk.map promptTime
      let agent := ak.map fun a => Int.ofNat (a + 1)
      let want := promptTimes ps agent
      let row := "{\"prompts\":" ++ jsonList (ps.map fun p => match p with | some t => jsonInt t | none => "null") ++
        ",\"agent\":" ++ jsonList (agent.map jsonInt) ++
        ",\"want\":" ++ jsonList (want.map fun w => jsonList [jsonInt w.1, jsonInt w.2]) ++ "}"
      let (rest, s4) := go c s3
      (row :: rest, s4)

end PromptTimeVectors

def emit (rows : List String) : IO Unit :=
  IO.println ("[\n" ++ ",\n".intercalate rows ++ "\n]")

def main (args : List String) : IO UInt32 := do
  match args with
  | ["versions"] => emit VersionVectors.rows; return 0
  | ["replies"] => emit (ReplyVectors.cases 2000 0 7 2026 ++ ReplyVectors.cases 300 13 28 1999); return 0
  | ["segments"] => emit (SegmentVectors.cases 300); return 0
  | ["prompttimes"] => emit (PromptTimeVectors.cases 2000 0 9 77 ++ PromptTimeVectors.cases 300 13 28 4242); return 0
  | _ => IO.eprintln "usage: lake exe vectors versions|replies|segments|prompttimes"; return 2
