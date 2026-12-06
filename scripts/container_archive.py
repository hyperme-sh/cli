"""Open a saved container image through a checked regular-file descriptor."""

from contextlib import contextmanager
import os
import stat
import tarfile


@contextmanager
def open_image_archive(path):
    fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
    with os.fdopen(fd, 'rb') as source:
        if not stat.S_ISREG(os.fstat(fd).st_mode):
            raise ValueError('Saved image must be a regular file')
        with tarfile.open(fileobj=source, mode='r:*') as archive:
            yield archive
