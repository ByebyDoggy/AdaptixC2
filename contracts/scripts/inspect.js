const { ethers } = require("hardhat");
(async () => {
  const rpc = process.env.BSC_RPC_URL || "https://bsc-rpc.publicnode.com";
  const p = new ethers.JsonRpcProvider(rpc);
  const abi = require("../artifacts/contracts/DomainRegistry.sol/DomainRegistry.json").abi;
  const c = new ethers.Contract(process.env.PROXY, abi, p);
  console.log("owner   :", await c.owner());
  console.log("domain  :", await c.domain());
  console.log("enabled :", await c.enabled());
  console.log("version :", (await c.version()).toString());
  console.log("endpoints:", JSON.stringify(await c.endpoints()));
})().catch(e => { console.error(e.message); process.exit(1); });
