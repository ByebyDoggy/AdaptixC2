const { ethers } = require("hardhat");

// Set the redundant callback list on a DomainRegistry v2 (or proxy pointing at one).
//   CONTRACT_ADDRESS=0x.. ENDPOINTS="abc.onion:4444,wss://host/ws?k=1" npx hardhat run scripts/set-endpoints.js --network <net>
// ENDPOINTS="" clears the list (agents fall back to their embedded callback addresses).
async function main() {
  const address = process.env.CONTRACT_ADDRESS;
  if (!address) throw new Error("CONTRACT_ADDRESS is required");
  const endpoints = (process.env.ENDPOINTS || "").split(",").map((s) => s.trim()).filter(Boolean);

  const [signer] = await ethers.getSigners();
  const registry = await ethers.getContractAt("DomainRegistry", address, signer);

  const tx = await registry.setEndpoints(endpoints);
  console.log("tx:", tx.hash);
  await tx.wait();

  const [eps, domain, enabled, version] = await registry.getConfigV2();
  console.log(JSON.stringify({
    endpoints: eps,
    domain,
    enabled,
    version: version.toString()
  }, null, 2));
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
