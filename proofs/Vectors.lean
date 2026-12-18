import Kiroku.Version

/-!
Writes the test vectors for `TestCompareVersionsMatchesModel` (internal/cli/update_test.go):
every pair of the inputs below, with what the model of `compareVersions` answers.

    cd proofs && lake exe vectors > ../testdata/proofs/compareversions.json

Inputs are written in hex, so that bytes that are not UTF-8 survive JSON.
-/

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

def hex (bs : Bytes) : String :=
  String.join (bs.map fun x => String.ofList [hexDigit (x.toNat / 16), hexDigit (x.toNat % 16)])

def main : IO Unit := do
  let rows := inputs.flatMap fun a => inputs.map fun c =>
    s!"\{\"a\":\"{hex a}\",\"b\":\"{hex c}\",\"want\":{(compareVersions a c).toGo}}"
  IO.println ("[\n" ++ ",\n".intercalate rows ++ "\n]")
