from tabulate import tabulate

ROWS = [["a\nb", 2], [3, 4]]


def test_accept():
    assert tabulate(ROWS, rowalign=("top", "bottom")) == tabulate(ROWS, rowalign=["top", "bottom"])
    assert tabulate(ROWS, rowalign=("bottom",)) == tabulate(ROWS, rowalign=["bottom"])
    headers = ["one two", "three four"]
    assert tabulate(ROWS, headers, maxheadercolwidths=(3, 5)) == tabulate(ROWS, headers, maxheadercolwidths=[3, 5])
