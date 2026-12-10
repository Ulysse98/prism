package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"prism/internal/compute"
	"prism/internal/crosschain"
	"prism/internal/p2p"
	"prism/internal/participation"
	"prism/internal/storage"
	"prism/internal/usefulwork"
)

type apiServer struct {
	quantumStrictSettlement *quantumStrictSettlementConfig
	dataPath                string
	stateMu                 sync.Mutex
	computeMarket           *compute.Marketplace
	settlements             *crosschain.SettlementStore
	quantumAuditPolicy      *usefulwork.QuantumQuorumPolicy
	quantumAuditTokenHash   *[32]byte
	quantumAuditBusy        atomic.Bool
	quantumAuditRate        quantumAuditRateLimiter
	quantumAuditEpoch       uint64
	faucetEnabled           bool
	faucetWallet            string
	faucetAmount            uint64
	walletTransfersEnabled  bool
}

type apiStatusResponse struct {
	Network       string `json:"network"`
	Version       string `json:"version"`
	Protocol      string `json:"protocol"`
	ChainID       string `json:"chainId"`
	WalletChainID string `json:"walletChainId"`
	Height        uint64 `json:"height"`
	Blocks        int    `json:"blocks"`
	Validators    int    `json:"validators"`
	TotalStake    uint64 `json:"totalStake"`
	TotalSupply   uint64 `json:"totalSupply"`
	ChainValid    bool   `json:"chainValid"`
	GenesisHash   string `json:"genesisHash"`
	LastHash      string `json:"lastHash"`
}

type apiHealthResponse struct {
	Status        string `json:"status"`
	Network       string `json:"network"`
	Version       string `json:"version"`
	Protocol      string `json:"protocol"`
	ChainID       string `json:"chainId"`
	WalletChainID string `json:"walletChainId"`
	Height        uint64 `json:"height"`
	ChainValid    bool   `json:"chainValid"`
}

type apiValidatorResponse struct {
	Name             string `json:"name"`
	Address          string `json:"address"`
	Stake            uint64 `json:"stake"`
	TotalBalance     uint64 `json:"totalBalance"`
	AvailableBalance uint64 `json:"availableBalance"`
}

type apiParticipationResponse struct {
	Name               string `json:"name"`
	Address            string `json:"address"`
	HumanityVerified   bool   `json:"humanityVerified"`
	BlocksProposed     uint64 `json:"blocksProposed"`
	UsefulWorkUnits    uint64 `json:"usefulWorkUnits"`
	ProposerScore      uint64 `json:"proposerScore"`
	UsefulWorkScore    uint64 `json:"usefulWorkScore"`
	ParticipationScore uint64 `json:"participationScore"`
}

type apiWorkResponse struct {
	Block         uint64   `json:"block"`
	Worker        string   `json:"worker"`
	WorkerAddress string   `json:"workerAddress"`
	Task          string   `json:"task"`
	TaskID        string   `json:"taskId"`
	Result        uint64   `json:"result"`
	ResultValues  []uint64 `json:"resultValues,omitempty"`
	Score         uint64   `json:"score"`
	Reward        uint64   `json:"reward"`
	Verified      bool     `json:"verified"`
	OutputHash    string   `json:"outputHash"`
	ProofID       string   `json:"proofId"`
	BlockHash     string   `json:"blockHash"`
}

type apiHumanityResponse struct {
	Block         uint64 `json:"block"`
	Name          string `json:"name"`
	Address       string `json:"address"`
	Provider      string `json:"provider"`
	Action        string `json:"action"`
	NullifierHash string `json:"nullifierHash"`
}

func runAPICommand(args []string) (exitCode int) {
	exitCode = 1
	flags := flag.NewFlagSet(
		"api",
		flag.ContinueOnError,
	)

	flags.SetOutput(os.Stdout)

	host := flags.String(
		"host",
		"127.0.0.1",
		"HTTP host/interface used by the Prism API",
	)

	port := flags.Int(
		"port",
		8080,
		"HTTP port used by the Prism API",
	)

	nodeData := flags.String(
		"data",
		"data/node-7001",
		"Prism node data directory exposed by the API",
	)

	faucetEnabled := flags.Bool(
		"faucet-enabled",
		false,
		"enable the Prism testnet faucet",
	)

	faucetWallet := flags.String(
		"faucet-wallet",
		"Alice",
		"local wallet used to fund testnet faucet requests",
	)

	faucetAmount := flags.Uint64(
		"faucet-amount",
		100,
		"fixed PRISM amount distributed by the testnet faucet",
	)
	walletTransfersEnabled := flags.Bool(
		"wallet-transfers-enabled",
		false,
		"allow experimental locally signed wallet transfers (local testnet only)",
	)

	quantumAuditPolicyPath := flags.String(
		"quantum-audit-policy",
		"",
		"local quantum audit verifier policy JSON",
	)
	quantumAuditTokenPath := flags.String(
		"quantum-audit-token-file",
		"",
		"local file containing the quantum audit bearer token",
	)
	quantumAuditEpochFlag := flags.Uint64(
		"quantum-audit-epoch",
		0,
		"positive epoch of the configured quantum audit policy",
	)
	quantumStrictPolicyPath := flags.String(
		"quantum-strict-policy",
		"",
		"local strict quantum settlement policy JSON",
	)

	quantumStrictEpochFlag := flags.Uint64(
		"quantum-strict-epoch",
		0,
		"positive strict quantum settlement policy epoch",
	)

	quantumCoherenceEnabled := flags.Bool(
		"quantum-coherence",
		false,
		"require experimental GHZ coherence settlement",
	)

	quantumCoherenceInit := flags.Bool(
		"quantum-coherence-init",
		false,
		"explicitly initialize coherence on a fresh isolated node",
	)

	if err := flags.Parse(args); err != nil {
		return
	}

	if (*quantumAuditPolicyPath == "") != (*quantumAuditTokenPath == "") {
		fmt.Println("Quantum audit policy and token file must both be configured")
		return
	}

	if *quantumAuditPolicyPath != "" && *host != "127.0.0.1" {
		fmt.Println("Quantum audit requires -host 127.0.0.1")
		return
	}
	if *quantumAuditPolicyPath != "" && *quantumAuditEpochFlag == 0 {
		fmt.Println("Quantum audit requires a positive policy epoch")
		return
	}

	if *quantumAuditPolicyPath == "" && *quantumAuditEpochFlag != 0 {
		fmt.Println("Quantum audit epoch requires an audit policy")
		return
	}
	if *port < 1 || *port > 65535 {
		fmt.Println(
			"Invalid API port:",
			*port,
		)
		return
	}

	if *faucetEnabled && *faucetAmount == 0 {
		fmt.Println(
			"Invalid faucet amount: must be greater than zero",
		)
		return
	}

	if *walletTransfersEnabled && *host != "127.0.0.1" {
		fmt.Println("Experimental wallet transfers require -host 127.0.0.1")
		return
	}
	if !storage.Exists(*nodeData) && !storage.ExistsPublic(*nodeData) {
		fmt.Println(
			"Prism API state not found:",
			*nodeData,
		)
		return
	}

	var quantumAuditTokenHash *[32]byte
	var quantumAuditPolicy *usefulwork.QuantumQuorumPolicy

	if *quantumAuditPolicyPath != "" {
		value, err := loadQuantumAuditPolicy(*quantumAuditPolicyPath)
		if err != nil {
			fmt.Println("Invalid quantum audit policy:", err)
			return
		}
		quantumAuditPolicy = &value

		tokenHash, err := loadQuantumAuditToken(*quantumAuditTokenPath)
		if err != nil {
			fmt.Println("Invalid quantum audit token file:", err)
			return
		}

		quantumAuditTokenHash = &tokenHash
	}
	runtimeLock, err := acquirePrismAPIRuntimeLock(*nodeData)
	if err != nil {
		fmt.Println("Prism API startup refused:", err)
		return
	}

	releaseRuntimeLock := true

	defer func() {
		if !releaseRuntimeLock {
			fmt.Println(
				"Prism API runtime lock retained after unclean shutdown.",
			)
			return
		}

		if err := runtimeLock.Release(); err != nil {
			exitCode = 1
			fmt.Println(
				"Unable to release Prism API runtime lock:",
				err,
			)
		}
	}()

	computeMarket, err :=
		compute.NewPersistentMarketplace(
			*nodeData,
		)
	if err != nil {
		fmt.Println(
			"Unable to load Prism Compute marketplace:",
			err,
		)
		return
	}

	defer func() {
		if err := computeMarket.Close(); err != nil {
			exitCode = 1
			fmt.Println(
				"Unable to close Prism Compute marketplace:",
				err,
			)
		}
	}()

	settlements, err :=
		crosschain.NewSettlementStore(
			*nodeData,
		)

	if err != nil {
		fmt.Println(
			"Unable to load cross-chain settlements:",
			err,
		)
		return
	}

	if err := configureQuantumAuditEpoch(
		*nodeData,
		quantumAuditPolicy,
		*quantumAuditEpochFlag,
	); err != nil {
		fmt.Println("Quantum audit startup refused:", err)
		return
	}

	strictConfig, err := configureQuantumCoherenceStartupV1(
		*nodeData,
		*quantumStrictPolicyPath,
		*quantumStrictEpochFlag,
		*host,
		*quantumCoherenceEnabled,
		*quantumCoherenceInit,
		computeMarket,
	)
	if err != nil {
		fmt.Println("Quantum strict startup refused:", err)
		return
	}

	api := &apiServer{
		quantumStrictSettlement: strictConfig,
		dataPath:                *nodeData,
		computeMarket:           computeMarket,
		settlements:             settlements,
		quantumAuditPolicy:      quantumAuditPolicy,
		quantumAuditTokenHash:   quantumAuditTokenHash,
		quantumAuditEpoch:       *quantumAuditEpochFlag,
		faucetEnabled:           *faucetEnabled,
		faucetWallet:            *faucetWallet,
		faucetAmount:            *faucetAmount,
		walletTransfersEnabled:  *walletTransfersEnabled,
	}

	mux := http.NewServeMux()

	mux.HandleFunc(
		"/api/v1/health",
		api.handleHealth,
	)

	mux.HandleFunc(
		"/api/v1/status",
		api.handleStatus,
	)

	mux.HandleFunc(
		"/metrics",
		api.handleMetrics,
	)
	mux.HandleFunc(
		"/api/v1/validators",
		api.handleValidators,
	)

	mux.HandleFunc(
		"/api/v1/wallets/",
		api.handleWalletByAddress,
	)
	mux.HandleFunc(
		"/api/v1/transactions",
		api.handleWalletTransactions,
	)
	mux.HandleFunc(
		"/api/v1/transactions/context",
		api.handleWalletSigningContext,
	)

	mux.HandleFunc(
		"/api/v1/faucet",
		api.handleFaucet,
	)

	mux.HandleFunc(
		"/api/v1/participation",
		api.handleParticipation,
	)

	mux.HandleFunc(
		"/api/v1/work",
		api.handleWork,
	)

	mux.HandleFunc(
		"/api/v1/humanity",
		api.handleHumanity,
	)

	mux.HandleFunc(
		"/api/v1/reserved",
		api.handleReserved,
	)
	mux.HandleFunc(
		"/api/v1/mine/tasks",
		api.handleMineTasks,
	)

	mux.HandleFunc(
		"/api/v1/mine/start",
		api.handleMineStart,
	)

	mux.HandleFunc(
		"/api/v1/mine/submit",
		api.handleMineSubmit,
	)

	mux.HandleFunc(
		"/api/v1/settlements",
		api.handleSettlements,
	)

	mux.HandleFunc(
		"/api/v1/settlements/",
		api.handleSettlementByRegistry,
	)

	mux.HandleFunc(
		"/api/v1/receipts/",
		api.handleReceiptByJob,
	)

	mux.HandleFunc(
		"/api/v1/compute/jobs",
		api.handleComputeJobs,
	)

	mux.HandleFunc(
		"/api/v1/compute/proofs/",
		api.handleComputeProofV064,
	)

	mux.HandleFunc(
		"/api/v1/compute/jobs/",
		api.handleComputeJobAction,
	)

	mux.HandleFunc("/api/v1/compute/jobs/{id}/quantum-audit", api.handleQuantumAudit)
	listenAddress := fmt.Sprintf(
		"%s:%d",
		*host,
		*port,
	)

	server := &http.Server{
		Addr:              listenAddress,
		Handler:           apiCORS(mux),
		ReadHeaderTimeout: 5 * time.Second,
	}

	fmt.Println("=== PRISM HTTP API ===")
	fmt.Println("Version:", prismVersion)
	fmt.Println("P2P protocol:", p2p.ProtocolVersion)
	fmt.Println("Node data:", *nodeData)
	fmt.Println("Listening:", listenAddress)
	fmt.Println()

	fmt.Println("Endpoints:")
	fmt.Println("  GET /api/v1/health")
	fmt.Println("  GET /api/v1/status")
	fmt.Println("  GET /metrics")
	fmt.Println("  GET /api/v1/validators")
	fmt.Println("  GET /api/v1/wallets/{address}")
	fmt.Println("  GET /api/v1/transactions?address={address}")
	fmt.Println("  GET /api/v1/transactions/context")
	fmt.Println("  POST /api/v1/transactions (opt-in local testnet)")
	fmt.Println("  POST /api/v1/faucet")
	fmt.Println("  GET /api/v1/participation")
	fmt.Println("  GET /api/v1/work")
	fmt.Println("  GET /api/v1/humanity")
	fmt.Println("  GET /api/v1/reserved")
	fmt.Println("  GET /api/v1/mine/tasks")
	fmt.Println("  POST /api/v1/mine/start")
	fmt.Println("  POST /api/v1/mine/submit")
	fmt.Println("  GET  /api/v1/receipts/{jobId}")
	fmt.Println("  GET  /api/v1/compute/jobs")
	fmt.Println("  GET  /api/v1/compute/jobs/{id}")
	fmt.Println("  POST /api/v1/compute/jobs")
	fmt.Println("  POST /api/v1/compute/jobs/{id}/claim")
	fmt.Println("  POST /api/v1/compute/jobs/{id}/complete")
	fmt.Println()

	fmt.Println(
		"Prism API running. Press Ctrl+C to stop.",
	)

	cleanShutdown, serveErr := servePrismAPIWithSignals(server)

	if !cleanShutdown {
		releaseRuntimeLock = false
	}

	if serveErr != nil {
		fmt.Println()
		fmt.Println("Prism API stopped:", serveErr)
	}
	if cleanShutdown && serveErr == nil {
		exitCode = 0
	}
	return
}

func (api *apiServer) handleHealth(
	writer http.ResponseWriter,
	request *http.Request,
) {
	if !apiGETOnly(writer, request) {
		return
	}

	chain, pos, _, err := api.loadState()
	if err != nil {
		apiWriteError(
			writer,
			http.StatusInternalServerError,
			err,
		)
		return
	}

	if len(chain.Blocks) == 0 {
		apiWriteError(
			writer,
			http.StatusInternalServerError,
			fmt.Errorf("blockchain is empty"),
		)
		return
	}

	// Do not change the legacy chainId here: PoUW workers read it as a
	// proof context. V2 wallets and the P2P handshake use the canonical
	// configured identity, exposed separately as walletChainId.
	walletChainID, err := chain.ChainID()
	if err != nil {
		apiWriteError(writer, http.StatusInternalServerError, err)
		return
	}

	genesis := chain.Blocks[0]
	last := chain.Blocks[len(chain.Blocks)-1]

	response := apiHealthResponse{
		Status:        "ok",
		Network:       "Prism",
		Version:       prismVersion,
		Protocol:      p2p.ProtocolVersion,
		ChainID:       p2p.MakeChainID(genesis.Hash),
		WalletChainID: walletChainID,
		Height:        last.Height,
		ChainValid:    chain.ValidateChain(pos),
	}

	apiWriteJSON(
		writer,
		http.StatusOK,
		response,
	)
}

func (api *apiServer) handleStatus(
	writer http.ResponseWriter,
	request *http.Request,
) {
	if !apiGETOnly(writer, request) {
		return
	}

	chain, pos, _, err := api.loadState()
	if err != nil {
		apiWriteError(
			writer,
			http.StatusInternalServerError,
			err,
		)
		return
	}

	if len(chain.Blocks) == 0 {
		apiWriteError(
			writer,
			http.StatusInternalServerError,
			fmt.Errorf("blockchain is empty"),
		)
		return
	}

	totalSupply, err := chain.TotalSupply()
	if err != nil {
		apiWriteError(
			writer,
			http.StatusInternalServerError,
			err,
		)
		return
	}

	// Preserve legacy proof identity for existing PoUW clients. Wallets
	// must use the canonical configured identity (walletChainId).
	walletChainID, err := chain.ChainID()
	if err != nil {
		apiWriteError(writer, http.StatusInternalServerError, err)
		return
	}

	genesis := chain.Blocks[0]
	last := chain.Blocks[len(chain.Blocks)-1]

	response := apiStatusResponse{
		Network:       "Prism",
		Version:       prismVersion,
		Protocol:      p2p.ProtocolVersion,
		ChainID:       p2p.MakeChainID(genesis.Hash),
		WalletChainID: walletChainID,
		Height:        last.Height,
		Blocks:        len(chain.Blocks),
		Validators:    len(pos.Validators),
		TotalStake:    pos.TotalStake(),
		TotalSupply:   totalSupply,
		ChainValid:    chain.ValidateChain(pos),
		GenesisHash:   genesis.Hash,
		LastHash:      last.Hash,
	}

	apiWriteJSON(
		writer,
		http.StatusOK,
		response,
	)
}

func (api *apiServer) handleValidators(
	writer http.ResponseWriter,
	request *http.Request,
) {
	if !apiGETOnly(writer, request) {
		return
	}

	chain, pos, wallets, err := api.loadState()
	if err != nil {
		apiWriteError(
			writer,
			http.StatusInternalServerError,
			err,
		)
		return
	}

	validators := make(
		[]apiValidatorResponse,
		0,
		len(pos.Validators),
	)

	for _, validator := range pos.Validators {
		totalBalance, err := chain.BalanceOf(
			validator.Address,
		)
		if err != nil {
			apiWriteError(
				writer,
				http.StatusInternalServerError,
				err,
			)
			return
		}

		availableBalance, err :=
			chain.AvailableBalanceOf(
				validator.Address,
			)
		if err != nil {
			apiWriteError(
				writer,
				http.StatusInternalServerError,
				err,
			)
			return
		}

		validators = append(
			validators,
			apiValidatorResponse{
				Name: walletNameForAddress(
					validator.Address,
					wallets,
				),
				Address:          validator.Address,
				Stake:            validator.Stake,
				TotalBalance:     totalBalance,
				AvailableBalance: availableBalance,
			},
		)
	}

	apiWriteJSON(
		writer,
		http.StatusOK,
		map[string]any{
			"validators": validators,
			"totalStake": pos.TotalStake(),
		},
	)
}

func (api *apiServer) handleParticipation(
	writer http.ResponseWriter,
	request *http.Request,
) {
	if !apiGETOnly(writer, request) {
		return
	}

	chain, pos, wallets, err := api.loadState()
	if err != nil {
		apiWriteError(
			writer,
			http.StatusInternalServerError,
			err,
		)
		return
	}

	scores, err := participation.Calculate(
		chain,
		pos,
		chain,
	)
	if err != nil {
		apiWriteError(
			writer,
			http.StatusInternalServerError,
			err,
		)
		return
	}

	results := make(
		[]apiParticipationResponse,
		0,
		len(scores),
	)

	for _, score := range scores {
		results = append(
			results,
			apiParticipationResponse{
				Name: walletNameForAddress(
					score.Address,
					wallets,
				),
				Address: score.Address,
				HumanityVerified: chain.IsVerified(
					score.Address,
				),
				BlocksProposed:     score.BlocksProposed,
				UsefulWorkUnits:    score.UsefulWorkUnits,
				ProposerScore:      score.ProposerScore,
				UsefulWorkScore:    score.UsefulWorkScore,
				ParticipationScore: score.ParticipationScore,
			},
		)
	}

	apiWriteJSON(
		writer,
		http.StatusOK,
		map[string]any{
			"humanityRequired": true,
			"participants":     results,
		},
	)
}

func (api *apiServer) handleWork(
	writer http.ResponseWriter,
	request *http.Request,
) {
	if !apiGETOnly(writer, request) {
		return
	}

	chain, _, wallets, err := api.loadState()
	if err != nil {
		apiWriteError(
			writer,
			http.StatusInternalServerError,
			err,
		)
		return
	}

	rewardsByProof, err := usefulWorkRewardsByProof(chain)
	if err != nil {
		apiWriteError(
			writer,
			http.StatusInternalServerError,
			err,
		)
		return
	}

	results := make(
		[]apiWorkResponse,
		0,
	)

	for blockIndex := len(chain.Blocks) - 1; blockIndex >= 0; blockIndex-- {
		block := chain.Blocks[blockIndex]

		for proofIndex := len(block.UsefulWork) - 1; proofIndex >= 0; proofIndex-- {
			proof := block.UsefulWork[proofIndex]

			verifyErr := usefulwork.VerifyProof(
				proof,
			)

			results = append(
				results,
				apiWorkResponse{
					Block: block.Height,
					Worker: walletNameForAddress(
						proof.Worker,
						wallets,
					),
					WorkerAddress: proof.Worker,
					Task:          proof.Task.Type,
					TaskID:        proof.Task.ID,
					Result:        proof.Result,
					ResultValues:  proof.ResultValues,
					Score:         proof.Score,
					Reward:        rewardsByProof[proof.ID],
					Verified:      verifyErr == nil,
					OutputHash:    proof.OutputHash,
					ProofID:       proof.ID,
					BlockHash:     block.Hash,
				},
			)
		}
	}

	apiWriteJSON(
		writer,
		http.StatusOK,
		map[string]any{
			"count":   len(results),
			"entries": results,
		},
	)
}

func (api *apiServer) handleHumanity(
	writer http.ResponseWriter,
	request *http.Request,
) {
	if !apiGETOnly(writer, request) {
		return
	}

	chain, _, wallets, err := api.loadState()
	if err != nil {
		apiWriteError(
			writer,
			http.StatusInternalServerError,
			err,
		)
		return
	}

	results := make(
		[]apiHumanityResponse,
		0,
	)

	seen := make(
		map[string]struct{},
	)

	for _, block := range chain.Blocks {
		for _, attestation := range block.Humanity {
			if _, exists := seen[attestation.Address]; exists {
				continue
			}

			seen[attestation.Address] = struct{}{}

			results = append(
				results,
				apiHumanityResponse{
					Block: block.Height,
					Name: walletNameForAddress(
						attestation.Address,
						wallets,
					),
					Address:       attestation.Address,
					Provider:      attestation.Provider,
					Action:        attestation.Action,
					NullifierHash: attestation.NullifierHash,
				},
			)
		}
	}

	apiWriteJSON(
		writer,
		http.StatusOK,
		map[string]any{
			"count":      len(results),
			"identities": results,
		},
	)
}
func apiGETOnly(
	writer http.ResponseWriter,
	request *http.Request,
) bool {
	if request.Method == http.MethodGet {
		return true
	}

	writer.Header().Set(
		"Allow",
		http.MethodGet,
	)

	apiWriteJSON(
		writer,
		http.StatusMethodNotAllowed,
		map[string]string{
			"error": "method not allowed",
		},
	)

	return false
}

func apiWriteError(
	writer http.ResponseWriter,
	status int,
	err error,
) {
	apiWriteJSON(
		writer,
		status,
		map[string]string{
			"error": err.Error(),
		},
	)
}

func apiWriteJSON(
	writer http.ResponseWriter,
	status int,
	value any,
) {
	writer.Header().Set(
		"Content-Type",
		"application/json; charset=utf-8",
	)

	writer.WriteHeader(status)

	encoder := json.NewEncoder(writer)
	encoder.SetIndent("", "  ")

	if err := encoder.Encode(value); err != nil {
		fmt.Println(
			"Unable to encode API response:",
			err,
		)
	}
}

func apiCORS(
	next http.Handler,
) http.Handler {
	return http.HandlerFunc(
		func(
			writer http.ResponseWriter,
			request *http.Request,
		) {
			writer.Header().Set(
				"Access-Control-Allow-Origin",
				"*",
			)

			writer.Header().Set(
				"Access-Control-Allow-Methods",
				"GET, POST, OPTIONS",
			)

			writer.Header().Set(
				"Access-Control-Allow-Headers",
				"Content-Type",
			)

			if request.Method == http.MethodOptions {
				writer.WriteHeader(
					http.StatusNoContent,
				)
				return
			}

			next.ServeHTTP(
				writer,
				request,
			)
		},
	)
}
