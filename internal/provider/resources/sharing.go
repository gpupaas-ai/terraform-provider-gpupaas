package resources

import (
	apiv1 "github.com/gpupaas-ai/gpupaas-go/apis/v1alpha1"
)

// The platform has no sharing for the resources the provider manages: none of them has a sharing attribute. The one
// helper left tells whether the API returned an unset or "None" sharing block, which a storage update compares.

// isDefaultSharing reports whether the API returned an unset or "None" sharing block with no workspaces or projects.
func isDefaultSharing(s *apiv1.DevSharingSpec) bool {
	if s == nil {
		return true
	}
	return (s.ShareMode == "" || s.ShareMode == "None") && len(s.Workspaces) == 0 && len(s.Projects) == 0
}
