from datetime import datetime, timedelta

from boltons.timeutils import decimal_relative_time, relative_time

BASE = datetime(2026, 1, 1, 12, 0, 0)


def test_accept():
    for offset, want in [
        (timedelta(seconds=59.6), "1 minute ago"),
        (timedelta(minutes=59, seconds=59), "1 hour ago"),
        (timedelta(hours=23, minutes=59), "1 day ago"),
        (timedelta(days=6, hours=18), "1 week ago"),
        (timedelta(minutes=59), "59 minutes ago"),
        (timedelta(hours=2), "2 hours ago"),
    ]:
        assert relative_time(BASE - offset, BASE) == want
    assert relative_time(BASE + timedelta(minutes=59, seconds=59), BASE) == "1 hour from now"
    assert decimal_relative_time(BASE - timedelta(minutes=59, seconds=59), BASE) == (1.0, "hour")
    assert decimal_relative_time(BASE - timedelta(minutes=59, seconds=30), BASE, ndigits=1) == (59.5, "minutes")
