package device

import (
	"context"
	"errors"
	"fmt"
)

const (
	mediaSignaturePendingReplacement = "!pending-replacement"
	mediaOwnershipCheckpointSize     = 16
)

type mediaOwnership struct {
	managedPaths       []string
	paths              map[string]struct{}
	signatures         map[string]string
	signatureSaveError error
}

type signatureCheckpointError struct {
	err error
}

func (err *signatureCheckpointError) Error() string {
	return fmt.Sprintf("checkpoint delivery signatures: %v", err.err)
}

func (err *signatureCheckpointError) Unwrap() error {
	return err.err
}

func loadMediaOwnership(managed []string) *mediaOwnership {
	ownership := &mediaOwnership{managedPaths: appendUniquePaths(nil, managed), paths: make(map[string]struct{}, len(managed))}
	for _, relative := range ownership.managedPaths {
		ownership.paths[relative] = struct{}{}
	}
	return ownership
}

func allowReplacingOwnedMedia(plan FilePlan, copies []FileCopy, owned map[string]struct{}) FilePlan {
	for _, copy := range copies {
		if _, exists := owned[copy.Relative]; exists {
			plan.ReplaceablePaths = appendUniquePaths(plan.ReplaceablePaths, []string{copy.Relative})
		}
	}
	return plan
}

func invalidateReplacementSignatures(root string, copies []FileCopy, ownership *mediaOwnership, files DeviceFiles) error {
	updated := cloneMediaSignatures(ownership.signatures)
	changed := false
	for _, copy := range copies {
		if _, owned := ownership.paths[copy.Relative]; !owned || updated[copy.Relative] == mediaSignaturePendingReplacement {
			continue
		}
		updated[copy.Relative] = mediaSignaturePendingReplacement
		changed = true
	}
	if !changed {
		return nil
	}
	if err := files.SaveMediaSignatures(root, updated); err != nil {
		return fmt.Errorf("invalidate delivery signatures before replacing managed media: %w", err)
	}
	ownership.signatures = updated
	return nil
}

func validateMediaCopies(root string, copies []FileCopy, ownership map[string]struct{}, files DeviceFiles) error {
	for _, copy := range copies {
		if _, err := inspectMediaDestination(root, copy.Relative, ownership, files); err != nil {
			return fmt.Errorf("validate media destination: %w", err)
		}
	}
	return nil
}

func checkpointPublishedMedia(root string, copies []FileCopy, signatures map[string]string, ownership *mediaOwnership, files DeviceFiles) error {
	if len(copies) == 0 {
		return nil
	}
	for _, copy := range copies {
		if _, exists := signatures[copy.Relative]; !exists {
			return fmt.Errorf("missing delivery signature for published media %q", copy.Relative)
		}
	}
	newPaths := make([]string, 0, len(copies))
	for _, copy := range copies {
		if _, exists := ownership.paths[copy.Relative]; !exists {
			newPaths = appendUniquePaths(newPaths, []string{copy.Relative})
		}
	}
	if len(newPaths) > 0 {
		committed := appendUniquePaths(ownership.managedPaths, newPaths)
		if err := files.SaveCommittedManagedPaths(root, committed); err != nil {
			return fmt.Errorf("checkpoint committed media ownership: %w", err)
		}
		ownership.managedPaths = committed
		for _, relative := range newPaths {
			ownership.paths[relative] = struct{}{}
		}
	}
	updated := cloneMediaSignatures(ownership.signatures)
	for _, copy := range copies {
		updated[copy.Relative] = signatures[copy.Relative]
	}
	ownership.signatures = updated
	if err := files.SaveMediaSignatures(root, updated); err != nil {
		return &signatureCheckpointError{err: err}
	}
	return nil
}

func applyMediaCopies(ctx context.Context, root string, plan FilePlan, copies []FileCopy, signatures map[string]string, ownership *mediaOwnership, files DeviceFiles, progress FileProgressFunc, batch int) (int, error) {
	transferred := 0
	replaceable := make(map[string]struct{}, len(plan.ReplaceablePaths))
	for _, relative := range plan.ReplaceablePaths {
		replaceable[relative] = struct{}{}
	}
	for start := 0; start < len(copies); start += mediaOwnershipCheckpointSize {
		end := start + mediaOwnershipCheckpointSize
		if end > len(copies) {
			end = len(copies)
		}
		group := copies[start:end]
		if err := invalidateReplacementSignatures(root, group, ownership, files); err != nil {
			return transferred, err
		}
		published := make([]FileCopy, 0, len(group))
		groupPlan := FilePlan{Copies: group, VerifyDevice: plan.VerifyDevice}
		for _, copy := range group {
			if _, exists := replaceable[copy.Relative]; exists {
				groupPlan.ReplaceablePaths = append(groupPlan.ReplaceablePaths, copy.Relative)
			}
		}
		groupPlan.CopyPublished = func(copy FileCopy) error {
			published = append(published, copy)
			return nil
		}
		var report FileProgressFunc
		if progress != nil {
			report = func(event FileProgress) {
				if event.Phase == "copy" {
					event.Completed += start
					event.Total = len(copies)
				}
				event.Batch = batch
				progress(event)
			}
		}
		applyErr := files.ApplyFilePlan(ctx, root, groupPlan, report)
		checkpointErr := checkpointPublishedMedia(root, published, signatures, ownership, files)
		transferred += len(published)
		var signatureErr *signatureCheckpointError
		if errors.As(checkpointErr, &signatureErr) {
			if ownership.signatureSaveError == nil {
				ownership.signatureSaveError = signatureErr.err
			}
			checkpointErr = nil
		}
		if checkpointErr != nil {
			if applyErr != nil {
				return transferred, fmt.Errorf("copy group failed: %w (checkpoint confirmed publications: %v)", applyErr, checkpointErr)
			}
			return transferred, checkpointErr
		}
		if applyErr != nil {
			return transferred, fmt.Errorf("copy group: %w", applyErr)
		}
	}
	return transferred, nil
}

func cloneMediaSignatures(source map[string]string) map[string]string {
	result := make(map[string]string, len(source))
	for relative, signature := range source {
		result[relative] = signature
	}
	return result
}
