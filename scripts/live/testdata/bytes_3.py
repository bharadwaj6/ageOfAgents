import pytest
from boltons.strutils import human2bytes


def test_accept():
    for text, want in [('126K', 129024), ('1.5M', 1572864), ('10', 10), ('10B', 10), (' 2k ', 2048), ('1Y', 1024 ** 8), ('0.00B', 0)]:
        got = human2bytes(text)
        assert got == want and type(got) is int
    for text in ('', 'K', '1X', '1.2.3K', 'ten', '1KK'):
        with pytest.raises(ValueError):
            human2bytes(text)
