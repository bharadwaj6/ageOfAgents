import pytest
from boltons.strutils import bytes2human


def test_accept():
    for value in (True, False):
        with pytest.raises(TypeError):
            bytes2human(value)
    assert bytes2human(1) == '1B'
