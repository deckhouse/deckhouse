# Changelog v1.78.15

## Fixes


 - **[deckhouse]** Include libgcc and libstdc++ in the Deckhouse controller and webhook-handler images so Python hooks and webhooks with manylinux wheels load without ImportError.
    The Deckhouse controller and webhook-handler pods will restart.
 - **[dhctl]** Delete the Kubernetes Node before recreating a CloudPermanent VM during `dhctl converge`.
