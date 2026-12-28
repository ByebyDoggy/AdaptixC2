const { expect } = require("chai");
const { ethers } = require("hardhat");

function findEvent(receipt, contract, name) {
  for (const log of receipt.logs) {
    try {
      const parsed = contract.interface.parseLog(log);
      if (parsed && parsed.name === name) return parsed;
    } catch (_) {}
  }
  return null;
}

describe("DomainRegistry", function () {
  let registry;
  let owner;
  let attacker;

  beforeEach(async function () {
    [owner, attacker] = await ethers.getSigners();
    const factory = await ethers.getContractFactory("DomainRegistry");
    registry = await factory.deploy("tcp.example.com", true);
    await registry.waitForDeployment();
  });

  it("starts with the configured domain and version 1", async function () {
    const [domain, enabled, version, updatedAt] = await registry.getConfig();
    expect(domain).to.equal("tcp.example.com");
    expect(enabled).to.equal(true);
    expect(version).to.equal(1n);
    expect(updatedAt > 0n).to.equal(true);
    expect(await registry.owner()).to.equal(owner.address);
  });

  it("owner can change the domain and event/version update", async function () {
    const tx = await registry.setDomain("c2.example.net");
    const receipt = await tx.wait();
    const event = findEvent(receipt, registry, "DomainUpdated");
    expect(event).to.not.equal(null);
    expect(event.args.domain).to.equal("c2.example.net");
    expect(event.args.enabled).to.equal(true);
    expect(event.args.version).to.equal(2n);

    const [domain, , version] = await registry.getConfig();
    expect(domain).to.equal("c2.example.net");
    expect(version).to.equal(2n);
  });

  it("owner can toggle enabled", async function () {
    await registry.setEnabled(false);
    expect(await registry.enabled()).to.equal(false);
    expect(await registry.version()).to.equal(2n);
  });

  it("owner can set domain and enabled together", async function () {
    await registry.setConfig("c2.example.org", false);
    const [domain, enabled, version] = await registry.getConfig();
    expect(domain).to.equal("c2.example.org");
    expect(enabled).to.equal(false);
    expect(version).to.equal(2n);
  });

  it("rejects non-owner writes", async function () {
    await expect(registry.connect(attacker).setDomain("evil.example")).to.be.revertedWith("not owner");
    await expect(registry.connect(attacker).setEnabled(false)).to.be.revertedWith("not owner");
    await expect(registry.connect(attacker).setConfig("evil.example", false)).to.be.revertedWith("not owner");
    await expect(registry.connect(attacker).transferOwnership(attacker.address)).to.be.revertedWith("not owner");
  });

  it("rejects invalid hosts", async function () {
    const bad = ["", "a/b", "a:b", "a b", "a\\b", "-a.com", "a.com-", "a".repeat(254)];
    for (const host of bad) {
      await expect(registry.setDomain(host)).to.be.revertedWith("invalid host");
    }
  });

  it("transfers ownership and the new owner can write", async function () {
    await registry.transferOwnership(attacker.address);
    expect(await registry.owner()).to.equal(attacker.address);
    await registry.connect(attacker).setDomain("new.example.com");
    expect(await registry.domain()).to.equal("new.example.com");
    await expect(registry.setDomain("old.example.com")).to.be.revertedWith("not owner");
  });

  it("rejects zero-address ownership transfer", async function () {
    await expect(registry.transferOwnership(ethers.ZeroAddress)).to.be.revertedWith("zero owner");
  });
});

describe("DomainRegistry v2 endpoints", function () {
  let registry;
  let owner;
  let other;

  beforeEach(async function () {
    [owner, other] = await ethers.getSigners();
    const factory = await ethers.getContractFactory("DomainRegistry");
    registry = await factory.deploy("tcp.example.com", true);
    await registry.waitForDeployment();
  });

  it("stores endpoints and keeps legacy domain in sync", async function () {
    await registry.setEndpoints(["abc.onion:4444", "wss://tcp2.example.com/ws?k=1"]);
    expect(await registry.endpoints()).to.deep.equal(["abc.onion:4444", "wss://tcp2.example.com/ws?k=1"]);
    expect(await registry.endpointCount()).to.equal(2n);
    expect(await registry.domain()).to.equal("abc.onion"); // legacy agents follow endpoints[0]
    expect(await registry.version()).to.equal(2n);
    const [endpoints, domain, enabled, version] = await registry.getConfigV2();
    expect(endpoints).to.deep.equal(["abc.onion:4444", "wss://tcp2.example.com/ws?k=1"]);
    expect(domain).to.equal("abc.onion");
    expect(enabled).to.equal(true);
    expect(version).to.equal(2n);
  });

  it("clearing endpoints leaves the legacy domain untouched", async function () {
    await registry.setEndpoints(["abc.onion:4444"]);
    await registry.setEndpoints([]);
    expect(await registry.endpointCount()).to.equal(0n);
    expect(await registry.domain()).to.equal("abc.onion");
    expect(await registry.version()).to.equal(3n);
  });

  it("rejects malformed or too many endpoints", async function () {
    await expect(registry.setEndpoints([""])).to.be.revertedWith("invalid endpoint");
    await expect(registry.setEndpoints(["has space.example:4444"])).to.be.revertedWith("invalid endpoint");
    await expect(registry.setEndpoints(["plainhost"])).to.be.revertedWith("invalid endpoint");
    await expect(registry.setEndpoints(new Array(17).fill("a.onion:80"))).to.be.revertedWith("too many endpoints");
  });

  it("only the owner sets endpoints", async function () {
    await expect(registry.connect(other).setEndpoints(["x.onion:80"])).to.be.revertedWith("not owner");
  });

  it("upgrades behind an ERC-1967 proxy and keeps state", async function () {
    const factory = await ethers.getContractFactory("DomainRegistry");
    const impl = await factory.deploy("", false);
    await impl.waitForDeployment();
    const initData = factory.interface.encodeFunctionData("initialize", ["a.onion", true, ["a.onion:80"]]);
    const proxyFactory = await ethers.getContractFactory("DomainRegistryProxy");
    const proxy = await proxyFactory.deploy(await impl.getAddress(), initData);
    await proxy.waitForDeployment();
    const reg = factory.attach(await proxy.getAddress());
    expect(await reg.owner()).to.equal(owner.address);
    expect(await reg.domain()).to.equal("a.onion");
    expect(await reg.endpoints()).to.deep.equal(["a.onion:80"]);

    // re-initialization through the proxy is rejected (guard runs before the body)
    await expect(reg.initialize("c.onion", true, [])).to.be.revertedWith("initialized");

    await reg.setEndpoints(["b.onion:4444"]);
    const impl2Factory = await ethers.getContractFactory("DomainRegistryV2ForTest");
    const impl2 = await impl2Factory.deploy();
    await impl2.waitForDeployment();
    await expect(reg.upgradeTo(await impl2.getAddress())).to.emit(reg, "Upgraded");
    expect(await impl2Factory.attach(await proxy.getAddress()).ping()).to.equal(42n);
    expect(await reg.endpoints()).to.deep.equal(["b.onion:4444"]);

    // direct calls on the implementation are rejected
    await expect(impl.upgradeTo(await impl2.getAddress())).to.be.revertedWith("not proxy");
    expect(await reg.proxiableUUID()).to.equal("0x52d1902d37057f7f0dc911b97b0e8a0d21bf6ad3f6a3bd0b6bd0a5c1ee0e2b0d");
  });
});
