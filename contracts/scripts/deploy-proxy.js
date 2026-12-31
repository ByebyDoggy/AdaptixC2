// Finish a BSC/Base deployment when the Hardhat script's ethers waitForDeployment trips over
// the node's pending-tx response (empty `to`): deploys the ERC-1967 proxy for an existing
// implementation and initializes it, polling eth_getTransactionReceipt directly.
//   IMPL=0x... DOMAIN=tcp.sweeper.channel ENABLED=true ENDPOINTS="a.onion:4444" \
//   BSC_OWNER_KEY=0x... npx hardhat run scripts/deploy-proxy.js --network bsc
const { ethers } = require("hardhat");

async function receipt(provider, hash) {
  for (let i = 0; i < 120; i++) {
    const r = await provider.send("eth_getTransactionReceipt", [hash]);
    if (r && r.blockNumber) return r;
    await new Promise((res) => setTimeout(res, 2000));
  }
  throw new Error("timeout waiting for receipt of " + hash);
}

async function main() {
  const implAddr = process.env.IMPL;
  if (!implAddr) throw new Error("IMPL required");
  const domain = process.env.DOMAIN || "tcp.sweeper.channel";
  const enabled = (process.env.ENABLED || "true").toLowerCase() !== "false";
  const endpoints = (process.env.ENDPOINTS || "").split(",").map((s) => s.trim()).filter(Boolean);

  const [signer] = await ethers.getSigners();
  const provider = signer.provider;
  const impl = await ethers.getContractFactory("DomainRegistry");
  const initData = impl.interface.encodeFunctionData("initialize", [domain, enabled, endpoints]);
  const proxyFactory = await ethers.getContractFactory("DomainRegistryProxy");
  const deployTx = await proxyFactory.getDeployTransaction(implAddr, initData);
  const nonce = await provider.getTransactionCount(await signer.getAddress(), "pending");
  const gasPrice = await provider.send("eth_gasPrice", []);
  const tx = await signer.sendTransaction({ data: deployTx.data, nonce, gasLimit: 2500000n, gasPrice: BigInt(gasPrice) });
  console.log("proxy deploy tx:", tx.hash);
  const r = await receipt(provider, tx.hash);
  if (r.status !== "0x1") throw new Error("proxy deploy reverted");
  const proxyAddr = r.contractAddress;
  console.log("proxy:", proxyAddr);

  const registry = impl.attach(proxyAddr).connect(signer);
  console.log("owner:", await registry.owner());
  console.log("domain:", await registry.domain());
  console.log("enabled:", await registry.enabled());
  console.log("endpoints:", JSON.stringify(await registry.endpoints()));
  console.log("version:", (await registry.version()).toString());
}

main().catch((err) => {
  console.error("ERR:", err.message || err);
  process.exit(1);
});
