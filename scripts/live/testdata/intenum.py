from enum import IntEnum

from tabulate import tabulate


class Color(IntEnum):
    RED = 1


class MyInt(int):
    pass


def test_accept():
    assert tabulate([[Color.RED], [MyInt(2)], [3]], floatfmt=".2f", tablefmt="plain").split() == ["1", "2", "3"]
    assert tabulate([[MyInt(12345)], [3]], intfmt=",", tablefmt="plain").split() == ["12,345", "3"]
    assert tabulate([[1.5], [2]], floatfmt=".2f", tablefmt="plain").split() == ["1.50", "2.00"]
    assert tabulate([[True], [False]], tablefmt="plain").split() == ["True", "False"]
