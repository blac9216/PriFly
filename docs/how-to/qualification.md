# Run a live qualification of a released PriFly

Kind: how-to

A live qualification tries a released PriFly on real services. Four kinds of run exist. What a run neither must nor may
name is refused. The item that builds a run settles its row, in `NEEDS` of `preflight.sh` and here.

| Run | It must name | It may name besides |
|---|---|---|
| `durability` | the host, the storage | the start secrets |
| `runtime` | the host, the storage, the start secrets, both AI subscriptions | the test repository with PriFly's GitHub App |
| `github` | the test repository with PriFly's GitHub App | the host, the storage, the start secrets |
| `recovery` | the host, a second host that never held this Factory, the storage, the start secrets | the test repository with PriFly's GitHub App |

What it names decides what the owner's word must cover: objects in the storage, containers, use of the subscriptions, the
test repository, the second host.

## Before the run

1. Write the manifest, as [`live-environment.json`](../../schemas/qualification/live-environment.json) describes it. It
   holds references, paths and numbers, never a secret. The host's reservation is P1's: 8 processors, 16 GiB of memory
   and 80 GiB of disk. `run_id` begins the name of everything the run makes.
2. Get the owner's word for this one run: what it may change, under which `run_id`, and until when. The manifest links it.
   No step of the run begins after that time.
3. See that no live test runs on GitHub, and let none start until step 5 is done. Then copy what earlier runs used from the
   test bucket's folder `prifly-ledger/` into the store, `p12a.json` and `harness.json`.
   The store is the same folder for every run, since only it knows which runs are still open.
4. Run `scripts/qualification/preflight/preflight.sh check --manifest FILE --store DIR`, with the released program for
   the host's own check in `PRIFLY_BOOTSTRAP`. The manifest names the first 32 digits of that program's digest.
5. After `READY`, put both files back into `prifly-ledger/`, before anything live begins. Without that, the next run would
   spend the same budget again.

It names everything that is missing at once, and then nothing live may run. `READY` means that everything is named, the
files of the credentials are there, the machine is fit, and the budget is enough. It also prints what the owner's word
must allow. Compare that with the link yourself: the check can't read it.

`READY` isn't a pass, and doesn't show that an account or a key is still accepted. Each run asks that first, before it
changes anything, and ends there if one isn't.

A second host isn't judged here: `recovery` asks `prifly-bootstrap -check` there first.

The whole budget counts as used from then on, so two runs can't spend it twice. The 2 hours of the AI tools (P12a) hold
for all runs together.

## After the run

Copy both files from `prifly-ledger/` again, as in step 3, because another run may have changed them. List what became of
each thing that the run made, one a line, and close the run, also if it failed. Then put both files back:

```text
used 300000000 4200 1800
removed prifly-7-a/objects
kept prifly-7-a-factory https://github.com/blac9216/PriFly/issues/7#issuecomment-1
```

`scripts/qualification/preflight/preflight.sh close --run-id ID --store DIR --left FILE`

`used` gives the measured bytes, requests and seconds of the AI tools, the copying included. Without it, the whole
budget stays used. What is kept needs the owner's word. If the closing was stopped halfway, run it again before you copy
anything. If the run is closed already, put both files back as they are: they may count too much, never too little.
Until a run is closed, no other one may start. Keep the store's folder of the run: it is the evidence of what was
allowed, and of what was cleaned up.
