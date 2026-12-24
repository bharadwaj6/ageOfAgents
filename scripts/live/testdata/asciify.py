from boltons.strutils import asciify


def test_accept():
    assert asciify("Ëa Éb ëc") == b"Ea Eb ec"
    assert asciify("Ïï") == b"Ii"
    assert asciify("Beyoncé") == b"Beyonce"
    assert asciify("äöü") == asciify("äöü")
