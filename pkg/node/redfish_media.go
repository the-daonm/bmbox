package node

import (
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
)

const (
	virtualMedia = manager + "/VirtualMedia"
	virtualCD    = virtualMedia + "/Cd"
	mediaInsert  = virtualCD + "/Actions/VirtualMedia.InsertMedia"
	mediaEject   = virtualCD + "/Actions/VirtualMedia.EjectMedia"
)

// media serves the virtual CD drive. It reports whether the path is one of
// its resources.
func (r *Redfish) media(w http.ResponseWriter, req *http.Request, path string) bool {
	if r.m.cfg.Media == "" {
		return false
	}
	switch path {
	case virtualMedia:
		r.get(w, req, collection(path, "VirtualMediaCollection", "Virtual Media Collection", virtualCD))
	case virtualCD:
		if req.Method == http.MethodPatch {
			r.patchMedia(w, req)
		} else {
			r.get(w, req, r.mediaDoc())
		}
	case mediaInsert:
		r.insertMedia(w, req)
	case mediaEject:
		r.ejectMedia(w, req)
	default:
		return false
	}
	return true
}

func (r *Redfish) mediaDoc() object {
	doc := object{
		"@odata.id": virtualCD, "@odata.type": "#VirtualMedia.v1_4_0.VirtualMedia",
		"Id": "Cd", "Name": "Virtual CD", "MediaTypes": []string{"CD", "DVD"},
		"Inserted": false, "Image": nil, "ImageName": nil, "ConnectedVia": "NotConnected",
		"WriteProtected": true, "VerifyCertificate": !r.skipVerify.Load(),
		"Actions": object{
			"#VirtualMedia.InsertMedia": object{"target": mediaInsert},
			"#VirtualMedia.EjectMedia":  object{"target": mediaEject},
		},
	}
	if md := r.m.Media(); md.Image != "" {
		doc["Inserted"], doc["Image"], doc["ImageName"], doc["ConnectedVia"] = true, md.Image, md.Name, "URI"
	}
	return doc
}

func (r *Redfish) patchMedia(w http.ResponseWriter, req *http.Request) {
	var body struct{ VerifyCertificate *bool }
	if !decode(w, req, &body) {
		return
	}
	if body.VerifyCertificate == nil {
		fail(w, http.StatusBadRequest, "only VerifyCertificate can be changed; use the InsertMedia and EjectMedia actions")
		return
	}
	r.skipVerify.Store(!*body.VerifyCertificate)
	reply(w, http.StatusOK, r.mediaDoc())
}

func (r *Redfish) insertMedia(w http.ResponseWriter, req *http.Request) {
	if !post(w, req) {
		return
	}
	var body struct {
		Image, UserName, Password string
		Inserted, WriteProtected  *bool
	}
	if !decode(w, req, &body) {
		return
	}
	if body.Inserted != nil && !*body.Inserted || body.WriteProtected != nil && !*body.WriteProtected {
		fail(w, http.StatusBadRequest, "an image can only be inserted, and only read")
		return
	}
	r.mediaDone(w, r.m.InsertMedia(req.Context(), body.Image, body.UserName, body.Password, !r.skipVerify.Load()))
}

func (r *Redfish) ejectMedia(w http.ResponseWriter, req *http.Request) {
	if !post(w, req) {
		return
	}
	_, _ = io.Copy(io.Discard, http.MaxBytesReader(w, req.Body, 64<<10)) // no parameters
	r.mediaDone(w, r.m.EjectMedia())
}

func (r *Redfish) mediaDone(w http.ResponseWriter, err error) {
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, errMediaBusy):
		fail(w, http.StatusConflict, err.Error())
	default:
		log.Printf("virtual media: %v", err)
		msg := err.Error()
		if strings.Contains(msg, "x509:") {
			msg += " (set VerifyCertificate to false to accept any certificate)"
		}
		fail(w, http.StatusBadRequest, msg)
	}
}
