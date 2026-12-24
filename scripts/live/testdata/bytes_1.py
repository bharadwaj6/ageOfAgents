from boltons.strutils import bytes2human


def test_accept():
    assert bytes2human(128991, si=True) == '129K'
    assert bytes2human(1000000, si=True) == '1M'
    assert bytes2human(999, si=True) == '999B'
    assert bytes2human(999999, si=True) == '1M'
    assert bytes2human(-1500, 1, si=True) == '-1.5K'
    assert bytes2human(128991) == bytes2human(128991, si=False) == '126K'
