require("@nomicfoundation/hardhat-ethers");
require("@nomicfoundation/hardhat-chai-matchers");

// Owner keys are read from the environment at run time and must never be committed.
const sepoliaKey = process.env.ETH_OWNER_KEY || null; // the registry owner/deployer key, env only
const bscKey = process.env.BSC_OWNER_KEY || null;
const baseKey = process.env.BASE_OWNER_KEY || null;

module.exports = {
  solidity: {
    version: "0.8.24",
    settings: { optimizer: { enabled: true, runs: 200 } }
  },
  networks: {
    hardhat: {},
    anvilLocal: {
      url: process.env.ANVIL_RPC_URL || "http://127.0.0.1:8545",
      chainId: 31337,
      accounts: process.env.ANVIL_OWNER_KEY ? [process.env.ANVIL_OWNER_KEY] : []
    },
    sepolia: {
      url: process.env.ETH_RPC_URL || "https://ethereum-sepolia-rpc.publicnode.com",
      chainId: 11155111,
      accounts: sepoliaKey ? [sepoliaKey] : []
    },
    bscTestnet: {
      url: process.env.BSC_RPC_URL || "https://data-seed-prebsc-1-s1.bnbchain.org:8545",
      chainId: 97,
      accounts: bscKey ? [bscKey] : []
    },
    bsc: {
      url: process.env.BSC_RPC_URL || "https://bsc-dataseed.bnbchain.org",
      chainId: 56,
      accounts: bscKey ? [bscKey] : []
    },
    base: {
      url: process.env.BASE_RPC_URL || "https://mainnet.base.org",
      chainId: 8453,
      accounts: baseKey ? [baseKey] : []
    }
  }
};
