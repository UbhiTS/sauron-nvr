# Sauron releases

Keep the NAS host, web client and LG TV app on one version, even when a change affects only one component. Use `python scripts/release.py --set X.Y.Z` from the repository root to update the versions together and build the LG package. Run `python scripts/release.py` before deployment.

Verify the live host, served web client and installed TV app versions separately. If a TV is offline or the owner asks to leave it off, report its last verified version and keep the matching package available for later.
