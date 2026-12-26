"""Release clean GGUF pages after the entire engine cgroup has stopped."""
import os
import stat
import sys

import backend
from install import MODELS

profile = backend.profiles(backend.mode())[sys.argv[1]]
for name in profile["weights"]:
    try:
        fd = os.open(MODELS / name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
        try:
            if stat.S_ISREG(os.fstat(fd).st_mode):
                os.posix_fadvise(fd, 0, 0, os.POSIX_FADV_DONTNEED)
        finally:
            os.close(fd)
    except OSError:
        # Page-cache eviction is advisory. Never drop unrelated system caches.
        pass
