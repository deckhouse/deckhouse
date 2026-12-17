---
title: How can I tell that the update was successful?
subsystems:
  - deckhouse
lang: en
---

If the [`DeckhouseUpdating`](../reference/alerts.html#deckhouse-deckhouseupdating) alert is gone, the update has finished.

You can also check the status of Deckhouse Platform releases in the cluster with the following command:

```shell
d8 k get deckhouserelease
```

Example output:

<!-- markdownlint-disable MD031 -->
```console
NAME       PHASE        TRANSITIONTIME   MESSAGE
v1.46.8    Superseded   13d
v1.46.9    Superseded   11d
v1.47.0    Superseded   4h12m
v1.47.1    Deployed     4h12m
```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

The `Deployed` status means the cluster has switched to the corresponding version,
but it doesn’t guarantee that the update has been successful.

To ensure the update completed successfully, check the state of the `deckhouse` Pod with the following command:

```shell
d8 k -n d8-system get pods -l app=deckhouse
```

Example output:

<!-- markdownlint-disable MD031 -->
```console
NAME                   READY  STATUS   RESTARTS  AGE
deckhouse-7844b47bcd-qtbx9  1/1   Running  0       1d
```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

- If the Pod is `Running` and shows `1/1` under `READY`, it means the update completed successfully.
- If the Pod is `Running` but shows `0/1` under `READY`, it means the update is still in progress.
  If it stays like this for more than 20–30 minutes, it may indicate a problem with Deckhouse Platform that requires investigation.
- If the Pod is not `Running`, it may indicate a problem with Deckhouse Platform that requires investigation.

#### If something goes wrong

- Check the logs using the following command:

  ```shell
  d8 k -n d8-system logs -f -l app=deckhouse | jq -Rr 'fromjson? | .msg'
  ```

- Collect debug information and contact [Deckhouse Platform technical support](/tech-support/).
