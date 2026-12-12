"""KIROKU_FAKE_NOW（ダミーデータとブラウザの時計の「今」）を確かめる。run.sh と tools/check.sh --e2e が、作り始める前に呼ぶ。

  python3 -I fakenow.py "$KIROKU_FAKE_NOW"   → 使えれば何も出さずに 0、使えなければわけを 1 行出して 1

未来の時刻は断る。kiroku は本当の時計より 1 日（maxTSAhead、internal/core/util.go）より先の時刻をありえない時刻として捨てるので、
ダミーデータの一部が黙って消え、e2e が製品の不具合のように何十件も落ちる。時差のない時刻も断る（gen.py はローカル時刻、
smoke.mjs のブラウザは UTC として読むので、食い違う）。
"""
import datetime as dt, sys

v = sys.argv[1] if len(sys.argv) > 1 else ""
example = "for example 2026-10-14T15:00:00+09:00"
try:
    t = dt.datetime.fromisoformat(v)
except ValueError:
    sys.exit(f"KIROKU_FAKE_NOW is not a date and time ({example}): {v!r}")
if t.tzinfo is None:
    sys.exit(f"KIROKU_FAKE_NOW needs a UTC offset ({example}): {v!r}")
now = dt.datetime.now(dt.timezone.utc)
if t > now:
    sys.exit(f"KIROKU_FAKE_NOW ({v}) is later than the real clock ({now.isoformat(timespec='seconds')}). "
             "kiroku drops timestamps more than a day ahead of the real clock, so part of the dummy data would silently go missing "
             "and the e2e would fail like a product bug. Use a time that is not in the future.")
