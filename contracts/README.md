# DomainRegistry (AdaptixC2 C2 domain control plane)

Owner-controlled host registry. The contract stores **host only** — no scheme,
path, port, or token. Agents read `domain()` / `enabled()` via `eth_call` and
rewrite the host of their embedded `wss://` URL.

## Test

```bash
npm install
npx hardhat test
```

## BSC testnet deploy

Set the owner key only in the local environment (never commit it):

```bash
export BSC_RPC_URL="https://data-seed-prebsc-1-s1.bnbchain.org:8545"
export BSC_OWNER_KEY="0x..."          # testnet owner key, local env only
export DOMAIN="tcp.sweeper.channel"
export ENABLED="true"
npx hardhat run scripts/deploy.js --network bscTestnet
```

The deploy script prints the contract address. Fund the owner address with
tBNB from https://www.bnbchain.org/en/testnet-faucet.

## Change the on-chain domain

```bash
export CONTRACT_ADDRESS="0x..."
export DOMAIN="tcp2.sweeper.channel"
export ENABLED="true"
npx hardhat run scripts/set-domain.js --network bscTestnet
```

Without `ENABLED`, only `setDomain` is called. With `ENABLED`, `setConfig`
updates both fields.

## Read current config

```bash
export CONTRACT_ADDRESS="0x..."
npx hardhat run scripts/read-config.js --network bscTestnet
```

## BSC testnet deployment (current)

- Contract: `0x63cd2A5cB365170bB852f3A7864383800B62DAe5`
- Chain ID: `97`
- RPC: `https://data-seed-prebsc-1-s1.bnbchain.org:8545`
- Initial domain: `tcp.sweeper.channel`
- `enabled`: `true`
- Owner: `0x400Dd6B76931c2Ca76745729d31d7142fBDC1512`

Teamserver build config lives in `data/chain.json`; operators can edit it in
the client under **Settings → C2 Domain / Chain**, refresh the on-chain status,
and copy the `setDomain(string)` calldata for an external owner wallet.

## Test wallet

Owner wallet used for the BSC testnet prototype:
`0x400Dd6B76931c2Ca76745729d31d7142fBDC1512`

The private key is supplied via `BSC_OWNER_KEY` at runtime and must never be
written to this repository, the teamserver config, or logs.

## v2: redundant endpoints + upgradeable proxy

v2 keeps every v1 function (`domain()`, `enabled()`, `setDomain`, `setEnabled`,
`setConfig`, `getConfig`) and adds:

| function | selector | purpose |
|---|---|---|
| `endpoints() (string[])` | `0x3e94325d` | up to 16 full callback addresses (`xyz.onion:4444`, `wss://host/ws?k=..`) |
| `endpointCount() (uint256)` | `0xa14a9c73` | number of endpoints |
| `setEndpoints(string[])` | `0x52b7f77b` | owner write; `domain` is re-synced to the host of `endpoints[0]` so v1 agents keep following it |
| `getConfigV2()` | `0xa69ceaf0` | `(endpoints, domain, enabled, version, updatedAt)` |
| `initialize(string,bool,string[])` | `0x8a7e19aa` | used when deployed behind `DomainRegistryProxy` |
| `upgradeTo(address)` / `proxiableUUID()` | `0x3659cfe6` / `0x52d1902d` | UUPS (ERC-1967 / ERC-1822) |

Agents (gopher `chain.go` v2) prefer `endpoints()` when non-empty and rotate through the
list; an RPC failure keeps the previous list; an empty list means "use the embedded
callback addresses".

### Deploy (proxy = upgradeable)

```bash
export ETH_RPC_URL="https://ethereum-sepolia-rpc.publicnode.com"
export ETH_OWNER_KEY="0x..."            # testnet owner key, local env only
export DOMAIN="abc.onion" ENABLED=true
export ENDPOINTS="abc.onion:4444,wss://tcp.example.com/ws?k=1"
export PROXY=true
npx hardhat run scripts/deploy.js --network sepolia     # prints the proxy address -> give THIS to agents
```

Without `PROXY=true` the registry is deployed directly (not upgradeable). `anvilLocal`
(chain 31337) is configured for local smoke tests (`ANVIL_OWNER_KEY`).

### Change the endpoint list

```bash
export CONTRACT_ADDRESS="0x..."         # the proxy
export ENDPOINTS="new1.onion:4444,new2.onion:4444"   # "" clears the list
npx hardhat run scripts/set-endpoints.js --network sepolia
npx hardhat run scripts/read-config.js --network sepolia
```

The MCP side (`mcp/chainctl.py`, tools `chain_info` / `chain_publish`) does the same
without Hardhat and, when no owner key is present, returns the calldata for an external
wallet to sign instead of sending.
