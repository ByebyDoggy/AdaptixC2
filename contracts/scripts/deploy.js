const { ethers } = require("hardhat");

// Deploy DomainRegistry v2.
//   DOMAIN=tcp.example.com ENABLED=true ENDPOINTS="a.onion:4444,b.onion:4444" PROXY=true \
//   npx hardhat run scripts/deploy.js --network <net>
// PROXY=true deploys the implementation plus an ERC-1967 proxy and prints the PROXY address
// (agents/gophers should use the proxy address so the logic can be upgraded later).
async function main() {
  const domain = process.env.DOMAIN || "tcp.sweeper.channel";
  const enabled = (process.env.ENABLED || "true").toLowerCase() !== "false";
  const endpoints = (process.env.ENDPOINTS || "").split(",").map((s) => s.trim()).filter(Boolean);
  const useProxy = (process.env.PROXY || "false").toLowerCase() === "true";

  const factory = await ethers.getContractFactory("DomainRegistry");
  const [signer] = await ethers.getSigners();
  let registry;

  if (useProxy) {
    const impl = await factory.deploy("", false);
    await impl.waitForDeployment();
    const initData = factory.interface.encodeFunctionData("initialize", [domain, enabled, endpoints]);
    const proxyFactory = await ethers.getContractFactory("DomainRegistryProxy");
    const proxy = await proxyFactory.deploy(await impl.getAddress(), initData);
    await proxy.waitForDeployment();
    registry = factory.attach(await proxy.getAddress()).connect(signer);
    console.log("implementation:", await impl.getAddress());
  } else {
    registry = await factory.deploy(domain, enabled);
    await registry.waitForDeployment();
    if (endpoints.length > 0) {
      const tx = await registry.connect(signer).setEndpoints(endpoints);
      await tx.wait();
    }
  }

  console.log("DomainRegistry:", await registry.getAddress());
  console.log("owner:", await registry.owner());
  console.log("domain:", await registry.domain());
  console.log("enabled:", await registry.enabled());
  console.log("endpoints:", JSON.stringify(await registry.endpoints()));
  console.log("version:", (await registry.version()).toString());
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
