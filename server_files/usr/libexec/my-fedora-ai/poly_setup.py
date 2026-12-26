"""Add the experimental single-shard IQ2 choice missing from PolyStrata's setup menu."""
import sys
from pathlib import Path

sys.path.insert(0, str(Path.cwd()))
import setup

name, sha = sys.argv[1:3]
del sys.argv[1:3]
family = setup.FAMILIES["nemochonk"]
family["models"]["UD-IQ2_XXS"] = dict(about="Unsloth IQ2", file=name, shards=1,
    download_gb=26.76, ram_gb=28, arena_gb=23, vram_beside_gb=6)
family["sha256"][name] = (26760020512, sha)
sys.exit(setup.main())
