package server

import "net/http"

// vehicleHistoryPrint adds open recalls and lets the seller omit prices.
func (s *Server) vehicleHistoryPrint(response http.ResponseWriter, request *http.Request) {
	data, err := s.historyPageData(request)
	if err != nil {
		s.notFound(response, err)
		return
	}
	data.HideCosts = request.URL.Query().Get("costs") == "hidden"
	data.Recalls, err = s.store.ListRecalls(request.Context(), &data.Vehicle.ID, false)
	if err != nil {
		s.fail(response, err)
		return
	}
	s.render(response, http.StatusOK, "history-print", data)
}
