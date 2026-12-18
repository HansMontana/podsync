package devicefs

import (
	"context"

	"github.com/HansMontana/podsync/internal/application/deviceport"
)

// Operations adapts device filesystem behavior to the sync application port.
type Operations struct{}

var _ deviceport.DeviceFiles = Operations{}

func New() Operations {
	return Operations{}
}

func (Operations) LoadManagedPaths(root string) ([]string, error) {
	return (Layout{Root: root}).LoadManagedPaths()
}

func (Operations) SaveCommittedManagedPaths(root string, paths []string) error {
	return (Layout{Root: root}).SaveCommittedManagedPaths(paths)
}

func (Operations) ClearPendingManagedPaths(root string) error {
	return (Layout{Root: root}).ClearPendingManagedPaths()
}

func (Operations) LoadMediaSignatures(root string) (map[string]string, error) {
	return (Layout{Root: root}).LoadMediaSignatures()
}

func (Operations) SaveMediaSignatures(root string, signatures map[string]string) error {
	return (Layout{Root: root}).SaveMediaSignatures(signatures)
}

func (Operations) BuildFilePlan(managed []string, copies []deviceport.FileCopy, playlists []deviceport.PlaylistFile, keep []string) (deviceport.FilePlan, error) {
	technicalCopies := make([]FileCopy, len(copies))
	for i, copy := range copies {
		technicalCopies[i] = FileCopy{Source: copy.Source, Relative: copy.Relative}
	}
	technicalPlaylists := make([]PlaylistFile, len(playlists))
	for i, playlist := range playlists {
		technicalPlaylists[i] = PlaylistFile{Relative: playlist.Relative, Content: playlist.Content}
	}
	plan, err := BuildFilePlan(managed, technicalCopies, technicalPlaylists, keep)
	if err != nil {
		return deviceport.FilePlan{}, err
	}
	return deviceport.FilePlan{
		Copies:           convertCopies(plan.Copies),
		Playlists:        convertPlaylists(plan.Playlists),
		Keep:             plan.Keep,
		Deletes:          plan.Deletes,
		ReplaceablePaths: plan.ReplaceablePaths,
		VerifyDevice:     plan.VerifyDevice,
	}, nil
}

func (Operations) ApplyFilePlan(ctx context.Context, root string, plan deviceport.FilePlan, progress deviceport.FileProgressFunc) error {
	technicalPlan := FilePlan{
		Copies:           convertTechnicalCopies(plan.Copies),
		Playlists:        convertTechnicalPlaylists(plan.Playlists),
		Keep:             plan.Keep,
		Deletes:          plan.Deletes,
		ReplaceablePaths: plan.ReplaceablePaths,
		VerifyDevice:     plan.VerifyDevice,
		CopyPublished:    convertTechnicalPublishedCopy(plan.CopyPublished),
	}
	var report FileProgressFunc
	if progress != nil {
		report = func(current FileProgress) {
			progress(deviceport.FileProgress{
				Phase: current.Phase, Started: current.Started, Completed: current.Completed, Total: current.Total,
				Relative: current.Relative, Bytes: current.Bytes, TotalBytes: current.TotalBytes,
				Unchanged: current.Unchanged, Err: current.Err,
			})
		}
	}
	return ApplyFilePlanWithProgress(ctx, root, technicalPlan, report)
}

func convertTechnicalPublishedCopy(report func(deviceport.FileCopy) error) func(FileCopy) error {
	if report == nil {
		return nil
	}
	return func(copy FileCopy) error {
		return report(deviceport.FileCopy{Source: copy.Source, Relative: copy.Relative})
	}
}

func (Operations) SafeDevicePath(root, relative string, allowMissing bool) (string, error) {
	return SafeDevicePath(root, relative, allowMissing)
}

func convertCopies(copies []FileCopy) []deviceport.FileCopy {
	result := make([]deviceport.FileCopy, len(copies))
	for i, copy := range copies {
		result[i] = deviceport.FileCopy{Source: copy.Source, Relative: copy.Relative}
	}
	return result
}

func convertTechnicalCopies(copies []deviceport.FileCopy) []FileCopy {
	result := make([]FileCopy, len(copies))
	for i, copy := range copies {
		result[i] = FileCopy{Source: copy.Source, Relative: copy.Relative}
	}
	return result
}

func convertPlaylists(playlists []PlaylistFile) []deviceport.PlaylistFile {
	result := make([]deviceport.PlaylistFile, len(playlists))
	for i, playlist := range playlists {
		result[i] = deviceport.PlaylistFile{Relative: playlist.Relative, Content: playlist.Content}
	}
	return result
}

func convertTechnicalPlaylists(playlists []deviceport.PlaylistFile) []PlaylistFile {
	result := make([]PlaylistFile, len(playlists))
	for i, playlist := range playlists {
		result[i] = PlaylistFile{Relative: playlist.Relative, Content: playlist.Content}
	}
	return result
}
