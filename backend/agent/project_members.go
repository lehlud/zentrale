package agent

import (
	"errors"
	"slices"

	"github.com/lklehnert/zentrale/domain"
)

func (engine *Engine) SetProjectMember(projectID, ownerID, memberID string, add bool) error {
	return engine.SetProjectMemberAccess(projectID, ownerID, memberID, add, false)
}

func (engine *Engine) SetProjectMemberAccess(projectID, ownerID, memberID string, add, readOnly bool) error {
	engine.configMu.Lock()
	defer engine.configMu.Unlock()

	var project domain.Project
	if err := engine.Store.Load("project", projectID, &project); err != nil || project.Owner() != ownerID {
		return errors.New("project owner required")
	}
	if project.Archived {
		return errors.New("project is archived")
	}
	if err := engine.projectAvailable(projectID); err != nil {
		return err
	}
	if memberID == ownerID {
		return errors.New("the project owner cannot be added or removed as a member")
	}

	if add {
		account, err := engine.Store.UserAccount(memberID)
		if err != nil || account.Disabled {
			return errors.New("active user not found")
		}
		if !slices.Contains(project.MemberIDs, memberID) {
			project.MemberIDs = append(project.MemberIDs, memberID)
		}
	} else {
		project.MemberIDs = slices.DeleteFunc(project.MemberIDs, func(id string) bool { return id == memberID })
	}

	project.ReadOnlyMemberIDs = slices.DeleteFunc(project.ReadOnlyMemberIDs, func(id string) bool { return id == memberID })
	if add && readOnly {
		project.ReadOnlyMemberIDs = append(project.ReadOnlyMemberIDs, memberID)
	}

	if err := engine.Store.Patch("project", project.ID, map[string]any{
		"memberIds": project.MemberIDs, "readOnlyMemberIds": project.ReadOnlyMemberIDs,
	}); err != nil {
		return err
	}
	engine.Emit("resources", "", nil)
	return nil
}
