package main

import (
	"fmt"
	"prism/internal/p2p"

	"prism/internal/compute"
	"prism/internal/crosschain"
	"prism/internal/mempool"
	"prism/internal/usefulwork"
)

type apiComputeSettlementResult struct {
	Job               compute.Job
	Block             uint64
	SettlementTxID    string
	BountyReward      uint64
	Recovered         bool
	CrossChainReceipt *crosschain.Receipt
}

func settleComputeJob(
	api *apiServer,
	jobID string,
	proof usefulwork.Proof,
) (apiComputeSettlementResult, error) {
	return settleComputeJobWithQuantumReports(
		api, jobID, proof, nil,
	)
}

func settleComputeJobWithQuantumReports(
	api *apiServer,
	jobID string,
	proof usefulwork.Proof,
	reports []usefulwork.QuantumSettlementReport,
) (apiComputeSettlementResult, error) {
	return settleComputeJobAtBoundary(
		api, jobID, proof, reports, nil,
	)
}

// The optional observer is an internal test seam.
// Production callers always pass nil.
func settleComputeJobAtBoundary(
	api *apiServer,
	jobID string,
	proof usefulwork.Proof,
	reports []usefulwork.QuantumSettlementReport,
	observe func(string),
) (apiComputeSettlementResult, error) {
	return settleComputeJobAtCoherenceBoundaryV1(
		api, jobID, proof, reports, nil, observe,
	)
}

// All settlement entry points share this locked boundary.
// No HTTP exposure or startup activation is added here.
func settleComputeJobAtCoherenceBoundaryV1(
	api *apiServer,
	jobID string,
	proof usefulwork.Proof,
	reports []usefulwork.QuantumSettlementReport,
	bundle *quantumCoherenceBundleV1,
	observe func(string),
) (apiComputeSettlementResult, error) {

	if api == nil {
		return apiComputeSettlementResult{},
			fmt.Errorf("API server cannot be nil")
	}

	if api.computeMarket == nil {
		return apiComputeSettlementResult{},
			fmt.Errorf("compute marketplace is unavailable")
	}

	api.stateMu.Lock()
	defer api.stateMu.Unlock()

	requireCoherence := api.quantumStrictSettlement != nil &&
		api.quantumStrictSettlement.RequireCoherence

	if err := verifyQuantumCoherenceModeV1(
		api.dataPath,
		api.quantumStrictSettlement,
		requireCoherence,
	); err != nil {
		return apiComputeSettlementResult{}, err
	}

	if bundle != nil && !requireCoherence {
		return apiComputeSettlementResult{},
			fmt.Errorf("coherence mode not configured")
	}

	job, err := api.computeMarket.Get(jobID)
	if err != nil {
		return apiComputeSettlementResult{}, err
	}

	switch job.Status {
	case compute.JobStatusClaimed:
		candidate := job

		if err := candidate.Complete(proof); err != nil {
			return apiComputeSettlementResult{}, err
		}

	case compute.JobStatusVerified:
		if job.ProofID != proof.ID {
			return apiComputeSettlementResult{},
				fmt.Errorf(
					"compute job already verified with another proof",
				)
		}

		if proof.Worker != job.Worker {
			return apiComputeSettlementResult{},
				fmt.Errorf(
					"proof worker does not own compute job",
				)
		}

		if proof.Task.ID != job.Task.ID {
			return apiComputeSettlementResult{},
				fmt.Errorf(
					"proof task does not match compute job",
				)
		}

		if err := usefulwork.VerifyProof(proof); err != nil {
			return apiComputeSettlementResult{}, err
		}

	default:
		return apiComputeSettlementResult{},
			fmt.Errorf(
				"compute job cannot be settled from status %s",
				job.Status,
			)
	}

	chain, pos, wallets, err := api.loadState()
	if err != nil {
		return apiComputeSettlementResult{}, err
	}

	if len(chain.Blocks) == 0 || chain.Blocks[0].Hash == "" {
		return apiComputeSettlementResult{}, fmt.Errorf(
			"cannot settle compute job without a genesis hash",
		)
	}
	chainID := p2p.MakeChainID(chain.Blocks[0].Hash)
	if proof.ProofVersion == usefulwork.ComputeProofVersion {
		if err := usefulwork.VerifyComputeProofContext(
			proof,
			jobID,
			chainID,
			chain.Blocks[0].Hash,
		); err != nil {
			return apiComputeSettlementResult{}, err
		}
	}

	strictQuantum := api.quantumStrictSettlement != nil &&
		job.Task.Type == usefulwork.TaskTypeQuantumSimulation

	if requireCoherence && strictQuantum && len(reports) != 0 {
		return apiComputeSettlementResult{},
			fmt.Errorf("legacy reports forbidden in coherence mode")
	}

	if strictQuantum {
		if err := verifyQuantumActiveSettlementPolicy(
			api.dataPath,
			*api.quantumStrictSettlement,
		); err != nil {
			return apiComputeSettlementResult{}, err
		}
	} else {
		if err := api.verifyQuantumCoherenceSettlementGateV1(
			job.Task, proof, reports, bundle, requireCoherence,
		); err != nil {
			return apiComputeSettlementResult{}, err
		}
	}

	var receipt *crosschain.Receipt

	if proof.ProofVersion == usefulwork.ComputeProofVersion {
		value, err := crosschain.NewReceipt(
			job.ID,
			proof.ID,
			proof.Worker,
			chainID,
		)
		if err != nil {
			return apiComputeSettlementResult{},
				fmt.Errorf(
					"cannot build cross-chain receipt: %w",
					err,
				)
		}

		receipt = &value
	}

	_, requesterWallet, err := resolveLocalWallet(
		job.Requester,
		wallets,
	)
	if err != nil {
		return apiComputeSettlementResult{},
			fmt.Errorf(
				"compute requester must be a local wallet: %w",
				err,
			)
	}

	if requesterWallet.Address == job.Worker {
		return apiComputeSettlementResult{},
			fmt.Errorf(
				"compute requester and worker cannot be identical",
			)
	}

	// Crash/retry recovery:
	//
	// If the blockchain block was saved successfully but persistence
	// of the compute marketplace failed, recognize the exact proof +
	// requester->worker bounty transaction and finalize the marketplace
	// state without paying twice.
	for _, block := range chain.Blocks {
		proofFound := false

		for _, existingProof := range block.UsefulWork {
			if existingProof.ID != proof.ID {
				continue
			}

			if existingProof.Worker != job.Worker {
				return apiComputeSettlementResult{},
					fmt.Errorf(
						"on-chain proof worker does not match compute job",
					)
			}

			if existingProof.Task.ID != job.Task.ID {
				return apiComputeSettlementResult{},
					fmt.Errorf(
						"on-chain proof task does not match compute job",
					)
			}

			proofFound = true
			break
		}

		if !proofFound {
			continue
		}

		for _, tx := range block.Transactions {
			if tx.From != requesterWallet.Address {
				continue
			}

			if tx.To != job.Worker {
				continue
			}

			if tx.Amount != job.Reward {
				continue
			}

			if strictQuantum && requireCoherence {
				record, err := verifyQuantumHistoricalCoherenceV1(
					api.dataPath, job.ID, tx.ID, proof,
				)
				if err != nil {
					return apiComputeSettlementResult{}, err
				}

				commitment, err :=
					verifyQuantumCoherenceJobCommitmentV1(
						api.dataPath, job.ID, proof,
					)
				if err != nil {
					return apiComputeSettlementResult{}, err
				}

				if err := compareQuantumCoherenceJobCommitmentV1(
					commitment, record,
				); err != nil {
					return apiComputeSettlementResult{}, err
				}

				mode, err := readQuantumCoherenceModeV1(api.dataPath)
				if err != nil {
					return apiComputeSettlementResult{}, err
				}

				if record.Epoch < mode.ActivationEpoch {
					return apiComputeSettlementResult{},
						fmt.Errorf("authorization predates coherence activation")
				}

				// Optional retry evidence must agree with the
				// committed authorization and current policy.
				if bundle != nil {
					if err := api.verifyQuantumCoherenceSettlementGateV1(
						job.Task, proof, reports, bundle, true,
					); err != nil {
						return apiComputeSettlementResult{}, err
					}

					if bundle.Evidence != record.Evidence {
						return apiComputeSettlementResult{},
							fmt.Errorf("historical coherence evidence conflict")
					}
				}
			} else if strictQuantum {
				if _, err := verifyQuantumHistoricalSettlementAuthorization(
					api.dataPath,
					job.ID,
					tx.ID,
					proof,
				); err != nil {
					return apiComputeSettlementResult{}, err
				}

				// Reports are optional for historical recovery.
				// If supplied, require valid current authorization.
				if len(reports) != 0 {
					if err := api.verifyQuantumSettlementGate(
						job.Task, proof, reports,
					); err != nil {
						return apiComputeSettlementResult{}, err
					}
				}
			}

			completedJob := job

			if job.Status != compute.JobStatusVerified {
				completedJob, err =
					api.computeMarket.Complete(
						jobID,
						proof,
					)

				if err != nil {
					return apiComputeSettlementResult{},
						fmt.Errorf(
							"cannot recover compute marketplace completion: %w",
							err,
						)
				}
			}

			return apiComputeSettlementResult{
				Job:               completedJob,
				Block:             block.Height,
				SettlementTxID:    tx.ID,
				BountyReward:      job.Reward,
				Recovered:         true,
				CrossChainReceipt: receipt,
			}, nil
		}

		return apiComputeSettlementResult{},
			fmt.Errorf(
				"proof %s is already on-chain without matching compute bounty transaction",
				proof.ID,
			)
	}

	if requireCoherence && strictQuantum {
		for _, existingBlock := range chain.Blocks {
			for _, existingProof := range existingBlock.UsefulWork {
				if existingProof.JobID == job.ID {
					return apiComputeSettlementResult{},
						fmt.Errorf("coherence job proof already committed")
				}
			}
		}
	}

	if job.Status == compute.JobStatusVerified {
		return apiComputeSettlementResult{},
			fmt.Errorf(
				"compute job is verified but its settlement transaction is missing",
			)
	}

	if strictQuantum {
		if err := api.verifyQuantumCoherenceSettlementGateV1(
			job.Task, proof, reports, bundle, requireCoherence,
		); err != nil {
			return apiComputeSettlementResult{}, err
		}
	}

	availableBalance, err :=
		chain.AvailableBalanceOf(
			requesterWallet.Address,
		)

	if err != nil {
		return apiComputeSettlementResult{}, err
	}

	if availableBalance < job.Reward {
		return apiComputeSettlementResult{},
			fmt.Errorf(
				"insufficient requester balance for compute bounty: have %d PRISM, need %d PRISM",
				availableBalance,
				job.Reward,
			)
	}

	pool := mempool.New()

	nonce, err := pool.NextNonce(
		requesterWallet.Address,
		chain,
	)
	if err != nil {
		return apiComputeSettlementResult{}, err
	}

	// The bounty transfer uses the canonical wallet ChainID; PoUW proof
	// context (chainID above) remains unchanged for receipt compatibility.
	tx, err := signLocalWalletTransferV2(
		chain, requesterWallet, job.Worker, job.Reward, nonce,
	)
	if err != nil {
		return apiComputeSettlementResult{}, err
	}

	if err := pool.Add(
		tx,
		chain,
	); err != nil {
		return apiComputeSettlementResult{}, err
	}

	if len(chain.Blocks) == 0 {
		return apiComputeSettlementResult{},
			fmt.Errorf("blockchain is empty")
	}

	lastBlock :=
		chain.Blocks[len(chain.Blocks)-1]

	proposer, err := pos.SelectProposer(
		lastBlock.Hash,
		lastBlock.Height+1,
	)
	if err != nil {
		return apiComputeSettlementResult{}, err
	}

	if strictQuantum {
		// Never supersede authorization for a committed tx.
		for _, existingBlock := range chain.Blocks {
			for _, existingTx := range existingBlock.Transactions {
				if existingTx.ID == tx.ID {
					return apiComputeSettlementResult{}, fmt.Errorf(
						"settlement transaction already committed",
					)
				}
			}
		}

		if requireCoherence {
			if bundle == nil {
				return apiComputeSettlementResult{},
					fmt.Errorf("coherence bundle required")
			}

			if err := prepareQuantumCoherenceAuthorizationV1(
				api.dataPath,
				job.ID,
				tx.ID,
				proof,
				*bundle,
				*api.quantumStrictSettlement,
			); err != nil {
				return apiComputeSettlementResult{}, fmt.Errorf(
					"cannot persist coherence authorization: %w", err,
				)
			}
		} else {
			if err := prepareQuantumSettlementAuthorization(
				api.dataPath,
				job.ID,
				tx.ID,
				proof,
				reports,
				*api.quantumStrictSettlement,
			); err != nil {
				return apiComputeSettlementResult{}, fmt.Errorf(
					"cannot persist strict settlement authorization: %w",
					err,
				)
			}
		}
	}

	if strictQuantum && observe != nil {
		observe("after-authorization")
	}

	// One atomic Prism block:
	//
	// 1. requester pays the marketplace bounty;
	// 2. worker proof is committed on-chain;
	// 3. normal PoUW consensus reward is applied independently.
	block, err := chain.AddBlock(
		pool.Transactions(),
		[]usefulwork.Proof{
			proof,
		},
		proposer.Address,
		pos,
	)
	if err != nil {
		return apiComputeSettlementResult{}, err
	}

	if err := api.saveState(
		chain,
		pos,
		wallets,
	); err != nil {
		return apiComputeSettlementResult{},
			fmt.Errorf(
				"cannot persist compute settlement block: %w",
				err,
			)
	}

	if strictQuantum && observe != nil {
		observe("after-chain-save")
	}

	completedJob, err :=
		api.computeMarket.Complete(
			jobID,
			proof,
		)

	if err != nil {
		return apiComputeSettlementResult{},
			fmt.Errorf(
				"compute settlement is on-chain in block %d but marketplace completion failed: %w",
				block.Height,
				err,
			)
	}

	return apiComputeSettlementResult{
		Job:               completedJob,
		Block:             block.Height,
		SettlementTxID:    tx.ID,
		BountyReward:      job.Reward,
		Recovered:         false,
		CrossChainReceipt: receipt,
	}, nil
}
